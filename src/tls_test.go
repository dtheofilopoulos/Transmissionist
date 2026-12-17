package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCert(t *testing.T, dir string, names ...string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "fullchain.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600)
	os.WriteFile(filepath.Join(dir, "privkey.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0600)
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestHTTPAndHTTPSOnOnePort(t *testing.T) {
	setupDirs(t)
	dsmCertDir = filepath.Join(t.TempDir(), "none")
	writeCert(t, filepath.Join(rootDir, "certs", "AbC123"), "dio.direct.quickconnect.to", "*.quickconnect.to")
	writeCert(t, filepath.Join(rootDir, "certs", "Other1"), "nas.example.com")
	port := freePort(t)
	updateConfig(func(c *Config) error { c.Port = port; return nil })
	certs = &certStore{byName: map[string]*certInfo{}}
	stop := make(chan struct{})
	defer close(stop)
	go gw.run(stop)
	base := fmt.Sprintf("127.0.0.1:%d", port)
	for i := 0; i < 100; i++ { // listening (gw's status may still be an earlier test's)
		if c, err := net.Dial("tcp", base); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	resp, err := http.Get("http://" + base + "/auth/check")
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("http: %v", err)
	}
	resp.Body.Close()
	for host, want := range map[string]string{"": "dio.direct.quickconnect.to", "nas.example.com": "nas.example.com", "x.quickconnect.to": "dio.direct.quickconnect.to"} {
		conn, err := tls.Dial("tcp", base, &tls.Config{InsecureSkipVerify: true, ServerName: host})
		if err != nil {
			t.Fatalf("https %q: %v", host, err)
		}
		got := conn.ConnectionState().PeerCertificates[0].Subject.CommonName
		conn.Close()
		if got != want {
			t.Errorf("certificate for %q: %s", host, got)
		}
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	resp, err = (&http.Client{Transport: tr}).Get("https://" + base + "/login")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("https page: %v", err)
	}
	resp.Body.Close()
	// From the internet over plain http: moved to https when a certificate
	// covers the address; an IP address or the home network stays as it is.
	for _, c := range []struct {
		host, remote string
		want         bool
	}{{"dio.direct.quickconnect.to:9092", "8.8.8.8:5000", true}, {"1.2.3.4:9092", "8.8.8.8:5000", false}, {"dio.direct.quickconnect.to:9092", "192.168.1.5:5000", false}} {
		req := httptest.NewRequest("GET", "/transmission/web/", nil)
		req.Host, req.RemoteAddr = c.host, c.remote
		rec := httptest.NewRecorder()
		if got := toHTTPS(rec, req); got != c.want || got && rec.Header().Get("Location") != "https://"+c.host+"/transmission/web/" {
			t.Errorf("%+v: %v %s", c, got, rec.Header().Get("Location"))
		}
	}
	req := httptest.NewRequest("POST", "/auth/login", nil)
	req.Host, req.RemoteAddr = "dio.direct.quickconnect.to:9092", "8.8.8.8:5000"
	rec := httptest.NewRecorder()
	if !toHTTPS(rec, req) || rec.Code != 403 {
		t.Error("sign-in over http from outside accepted")
	}
	// A client that connects and says nothing doesn't hold up others.
	idle, _ := net.Dial("tcp", base)
	defer idle.Close()
	resp, err = http.Get("http://" + base + "/auth/check")
	if err != nil {
		t.Fatalf("blocked by an idle client: %v", err)
	}
	resp.Body.Close()
}
