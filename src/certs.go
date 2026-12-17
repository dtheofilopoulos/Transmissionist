package main

import (
	"crypto/tls"
	"crypto/x509"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DSM's certificates, by the names they cover. DSM keeps them where only
// root can read them, so the package's root task copies them into
// /usr/local/etc/transmissionist/certs, readable by the package's group
// (scripts/root-helper.sh); when this runs as root it reads DSM's folder
// directly. Looked at again every 10 minutes, so a renewed
// certificate is used without a restart.
var dsmCertDir = envOr("TRANSMISSIONIST_DSM_CERTS", "/usr/syno/etc/certificate/_archive")

type certInfo struct {
	cert    *tls.Certificate
	names   []string
	expires time.Time
	id      string
}

type certStore struct {
	mu      sync.Mutex
	byName  map[string]*certInfo
	def     *certInfo
	stamp   string
	checked time.Time
	soonest time.Time // the first loaded certificate to expire
}

var certs = &certStore{byName: map[string]*certInfo{}}

func certRoots() []string {
	return []string{filepath.Join(rootDir, "certs"), dsmCertDir}
}

func (s *certStore) refresh(force bool) {
	s.mu.Lock()
	if !force && time.Since(s.checked) < 10*time.Minute {
		s.mu.Unlock()
		return
	}
	s.checked = time.Now()
	s.mu.Unlock()

	type found struct{ id, chain, key string }
	var list []found
	var stamp strings.Builder
	defaultID := ""
	for _, root := range certRoots() {
		if b, err := os.ReadFile(filepath.Join(root, "DEFAULT")); err == nil && defaultID == "" {
			defaultID = strings.TrimSpace(string(b))
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			d := filepath.Join(root, e.Name())
			chain, key := filepath.Join(d, "fullchain.pem"), filepath.Join(d, "privkey.pem")
			ci, err1 := os.Stat(chain)
			ki, err2 := os.Stat(key)
			if err1 != nil || err2 != nil {
				continue
			}
			list = append(list, found{e.Name(), chain, key})
			stamp.WriteString(d + ci.ModTime().String() + ki.ModTime().String() + ";")
		}
	}
	stamp.WriteString(defaultID)
	s.mu.Lock()
	// The same files, unless one of them has expired since (then it's dropped).
	same := stamp.String() == s.stamp && (s.soonest.IsZero() || time.Now().Before(s.soonest))
	s.mu.Unlock()
	if same {
		return
	}

	c := currentConfig()
	byName := map[string]*certInfo{}
	var def, dsmDef, first *certInfo
	var soonest time.Time
	now := time.Now()
	for _, f := range list {
		pair, err := tls.LoadX509KeyPair(f.chain, f.key)
		if err != nil {
			log.Printf("certificate %s: can't load it (%v)", f.id, err)
			continue
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			continue
		}
		if leaf.NotAfter.Before(now) {
			continue // expired: never offered
		}
		names := append([]string(nil), leaf.DNSNames...)
		if len(names) == 0 && leaf.Subject.CommonName != "" {
			names = []string{leaf.Subject.CommonName}
		}
		for i := range names {
			names[i] = strings.ToLower(names[i])
		}
		ci := &certInfo{cert: &pair, names: names, expires: leaf.NotAfter, id: f.id}
		if soonest.IsZero() || leaf.NotAfter.Before(soonest) {
			soonest = leaf.NotAfter
		}
		for _, n := range names {
			if old, ok := byName[n]; !ok || old.expires.Before(ci.expires) {
				byName[n] = ci
			}
		}
		if first == nil {
			first = ci
		}
		if f.id == defaultID && dsmDef == nil {
			dsmDef = ci
		}
		for _, n := range names {
			want := strings.ToLower(c.TLSName)
			if want != "" && (n == want || strings.HasSuffix(n, "."+want)) {
				if def == nil || def.expires.Before(ci.expires) {
					def = ci
				}
			}
		}
	}
	if def == nil {
		def = dsmDef
	}
	if def == nil {
		def = first
	}
	s.mu.Lock()
	s.byName, s.def, s.stamp, s.soonest = byName, def, stamp.String(), soonest
	s.mu.Unlock()
	if len(byName) > 0 {
		var ns []string
		for n := range byName {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		log.Printf("HTTPS for: %s", strings.Join(ns, ", "))
	}
}

func (s *certStore) pick(host string) *certInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host != "" {
		if c, ok := s.byName[host]; ok {
			return c
		}
		if i := strings.Index(host, "."); i > 0 {
			if c, ok := s.byName["*"+host[i:]]; ok {
				return c
			}
		}
	}
	return s.def
}

// covers: a certificate names this host itself (not just the fallback).
func (s *certStore) covers(host string) bool {
	s.refresh(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	if _, ok := s.byName[host]; ok {
		return true
	}
	if i := strings.Index(host, "."); i > 0 {
		_, ok := s.byName["*"+host[i:]]
		return ok
	}
	return false
}

func (s *certStore) available() bool {
	s.refresh(false)
	return s.pick("") != nil
}

func (s *certStore) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			s.refresh(false)
			c := s.pick(h.ServerName)
			if c == nil {
				return nil, errNoCert
			}
			return c.cert, nil
		},
	}
}

type certSummary struct {
	Names   []string  `json:"names"`
	Expires time.Time `json:"expires"`
}

func (s *certStore) summary() *certSummary {
	s.refresh(false)
	c := s.pick("")
	if c == nil {
		return nil
	}
	return &certSummary{Names: c.names, Expires: c.expires}
}

type certErr string

func (e certErr) Error() string { return string(e) }

const errNoCert = certErr("no certificate")
