package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Addresses: where the web UI is, at home and away. Synology answers for
// <address with dashes>.<QuickConnect ID>.direct.quickconnect.to with the
// address written in the name, and the QuickConnect certificate covers them
// all (*.<ID>.direct.quickconnect.to). The ID comes from the certificate,
// nothing set by hand.
//
//   - Home: the NAS's own address, 10-27-27-100.<ID>.direct.quickconnect.to
//     (the address itself over http when the certificate doesn't name it).
//   - Away: a name of your own when a DSM certificate names it and it points
//     at the home (a Synology DDNS name, say): the same every time. Otherwise
//     the home's public address, 91-138-130-157.<ID>...; that one changes
//     when the provider gives a new address, so it's looked up every few
//     minutes and the web UI learns the new name whenever it reaches the NAS.
//
// The web UI moves itself to whichever one answers.
type Addresses struct {
	Home string `json:"home,omitempty"`
	Away string `json:"away,omitempty"`
}

const qcDirect = ".direct.quickconnect.to"

// quickConnectID: the ID in the certificate's names ("jeltz" in
// jeltz.direct.quickconnect.to, *.jeltz.direct.quickconnect.to or
// 192-168-1-10.jeltz.direct.quickconnect.to). "" without one.
func quickConnectID() string {
	certs.refresh(false)
	certs.mu.Lock()
	defer certs.mu.Unlock()
	// The certificate DSM uses by default first: an old one could still
	// carry a former ID.
	if certs.def != nil {
		for _, n := range certs.def.names {
			if id := qcIDFromName(n); id != "" {
				return id
			}
		}
	}
	best := ""
	for n := range certs.byName {
		if id := qcIDFromName(n); id != "" && (best == "" || id < best) {
			best = id // the same one every time when there are several
		}
	}
	return best
}

func qcIDFromName(n string) string {
	n = strings.ToLower(strings.TrimPrefix(n, "*."))
	if !strings.HasSuffix(n, qcDirect) {
		return ""
	}
	labels := strings.Split(strings.TrimSuffix(n, qcDirect), ".")
	id := labels[len(labels)-1]
	if !validQCID(id) {
		return ""
	}
	return id
}

// validQCID: letters, digits and dashes, starting with a letter (Synology's rule).
func validQCID(s string) bool {
	if s == "" || len(s) > 63 || s[0] < 'a' || s[0] > 'z' || s[len(s)-1] == '-' {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// lanIP: this NAS's address on the home network, the one its internet
// traffic leaves from. (No packet is sent: a UDP "dial" only picks a route.)
var lanIP = func() net.IP {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer c.Close()
	ua, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || ua.IP == nil || !ua.IP.IsPrivate() {
		return nil
	}
	return ua.IP.To4()
}

func currentAddresses() Addresses {
	c := currentConfig()
	_, _, httpsNow := gw.status()
	id := quickConnectID()
	var a Addresses
	url := func(https bool, host string) string {
		scheme := "http"
		if https {
			scheme = "https"
		}
		return fmt.Sprintf("%s://%s:%d/transmission/web/", scheme, host, c.Port)
	}
	if n := ddnsName(); n != "" && httpsNow && certs.covers(n) {
		// A name of your own (Synology DDNS, say) that points at the home
		// and has a certificate: the same address every time. Over HTTPS
		// only, so a wrong DNS answer can't send a password elsewhere.
		a.Away = url(true, n)
	} else if ip := publicIP(); id != "" && ip != nil {
		host := strings.ReplaceAll(ip.String(), ".", "-") + "." + id + qcDirect
		a.Away = url(httpsNow && certs.covers(host), host)
	}
	if ip := lanIP(); ip != nil {
		if id != "" {
			host := strings.ReplaceAll(ip.String(), ".", "-") + "." + id + qcDirect
			if httpsNow && certs.covers(host) {
				a.Home = url(true, host)
			}
		}
		if a.Home == "" {
			a.Home = url(false, ip.String())
		}
	}
	return a
}

// ping: "this is Transmissionist, and it answers". Open to everyone (it says
// nothing more), so the web UI can tell from another address whether this one
// is reachable from where it is now.
func pingHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// The home's public address, as the internet sees the NAS. Asked over
// HTTPS first (an answer over plain http could be changed on the way), of
// ipify, then Synology's own checker (the one DSM uses); looked at again every 5 minutes (30 seconds after a failure).
// Transmissionist's traffic doesn't go through the VPN,
// so this is the home's address, not NordVPN's.
var pub struct {
	sync.Mutex
	ip      net.IP
	ddns    string    // a certificate's name that points at ip
	next    time.Time // when to look again
	running bool
}

// HTTPS first: an answer over plain http could be changed on the way.
var publicIPSources = strings.Split(envOr("TRANSMISSIONIST_CHECKIP", "https://api.ipify.org/,https://checkip.synology.com/,http://checkip.synology.com/"), ",")

var ipv4Re = regexp.MustCompile(`\b(\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3})\b`)

// publicIP: the last known address straight away; a fresh look in the
// background when it's older than 5 minutes.
func publicIP() net.IP {
	pub.Lock()
	ip, stale := pub.ip, !time.Now().Before(pub.next)
	if stale && !pub.running {
		pub.running = true
		go refreshPublicIP()
	}
	pub.Unlock()
	return ip
}

// ddnsName: a name of the NAS's certificates (not QuickConnect's, not a
// wildcard) that points at the home's public address, such as
// jeltz.synology.me with Synology DDNS. "" without one.
func ddnsName() string {
	publicIP()
	pub.Lock()
	defer pub.Unlock()
	return pub.ddns
}

var lookupHost = func(ctx context.Context, h string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, h)
}

// sure: false when a lookup failed and nothing matched (try again soon,
// keep the name known before).
func findDDNS(ip net.IP) (name string, sure bool) {
	if ip == nil {
		return "", true
	}
	certs.refresh(false)
	certs.mu.Lock()
	var names []string
	for n := range certs.byName {
		if !strings.HasPrefix(n, "*.") && net.ParseIP(n) == nil && strings.Contains(n, ".") &&
			!strings.HasSuffix(n, ".quickconnect.to") && !strings.HasSuffix(n, ".local") {
			names = append(names, n)
		}
	}
	certs.mu.Unlock()
	sort.Strings(names)
	sure = true
	// One deadline for all of them, so slow DNS can't hold things up long.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, n := range names {
		addrs, err := lookupHost(ctx, n)
		if err != nil {
			var de *net.DNSError
			if !(errors.As(err, &de) && de.IsNotFound) {
				sure = false
			}
			continue
		}
		for _, a := range addrs {
			if x := net.ParseIP(a); x != nil && x.Equal(ip) {
				return n, true
			}
		}
	}
	return "", sure
}

func refreshPublicIP() {
	looked := lookPublicIP()
	pub.Lock()
	if looked != nil {
		if pub.ip != nil && !pub.ip.Equal(looked) {
			log.Printf("the home's public address changed: %s (was %s)", looked, pub.ip)
		}
		pub.ip = looked // known at once, before the names are checked
	}
	ip := pub.ip
	pub.Unlock()
	ddns, sure := findDDNS(ip) // outside the lock: it asks DNS
	pub.Lock()
	defer pub.Unlock()
	pub.running = false
	if sure {
		pub.ddns = ddns
	}
	if looked == nil || !sure {
		pub.next = time.Now().Add(30 * time.Second) // keep what's known; soon again
		return
	}
	pub.next = time.Now().Add(4*time.Minute + 30*time.Second) // before the next tick
}

func lookPublicIP() net.IP {
	cl := &http.Client{Timeout: 8 * time.Second}
	for _, src := range publicIPSources {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			cancel()
			continue
		}
		r, err := cl.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			r.Body.Close()
			if m := ipv4Re.FindString(string(b)); r.StatusCode == 200 && m != "" {
				if ip := net.ParseIP(m).To4(); ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
					cancel()
					return ip
				}
			}
		}
		cancel()
	}
	return nil
}

// watchPublicIP: keep the address fresh, so the away name is right when
// someone asks.
func watchPublicIP(stop <-chan struct{}) {
	t := time.NewTicker(30 * time.Second) // publicIP looks only when due
	defer t.Stop()
	for {
		publicIP()
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}
