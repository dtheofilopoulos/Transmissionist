package main

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestQCIDFromName(t *testing.T) {
	for n, want := range map[string]string{
		"jeltz.direct.quickconnect.to":              "jeltz",
		"*.jeltz.direct.quickconnect.to":            "jeltz",
		"192-168-1-10.jeltz.direct.quickconnect.to": "jeltz",
		"Jeltz.Direct.QuickConnect.to":              "jeltz",
		"jeltz.quickconnect.to":                     "",
		"jeltz.synology.me":                         "",
		"1abc.direct.quickconnect.to":               "",
		"direct.quickconnect.to":                    "",
	} {
		if got := qcIDFromName(n); got != want {
			t.Errorf("qcIDFromName(%q) = %q, want %q", n, got, want)
		}
	}
}

func TestPublicIPParse(t *testing.T) {
	for in, want := range map[string]string{
		"<html><body>Current IP Address: 91.138.130.157</body></html>": "91.138.130.157",
		"46.103.247.138\n": "46.103.247.138",
	} {
		if got := ipv4Re.FindString(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

// No lookups of the public address from tests.
func init() { publicIPSources = nil }

func TestFindDDNS(t *testing.T) {
	old := lookupHost
	defer func() { lookupHost = old }()
	lookupHost = func(_ context.Context, h string) ([]string, error) {
		switch h {
		case "jeltz.synology.me":
			return []string{"91.138.130.157"}, nil
		case "stale.example.com":
			return []string{"46.103.247.138"}, nil
		}
		if h == "gone.example.org" {
			return nil, &net.DNSError{Err: "no such host", Name: h, IsNotFound: true}
		}
		return nil, errors.New("timeout")
	}
	certs.mu.Lock()
	saved := certs.byName
	certs.checked = time.Now() // no reload from disk during the test
	certs.byName = map[string]*certInfo{
		"*.jeltz.direct.quickconnect.to": {}, "jeltz.synology.me": {}, "*.jeltz.synology.me": {}, "stale.example.com": {}, "gone.example.org": {},
	}
	certs.mu.Unlock()
	defer func() { certs.mu.Lock(); certs.byName = saved; certs.mu.Unlock() }()
	if got, sure := findDDNS(net.ParseIP("91.138.130.157")); got != "jeltz.synology.me" || !sure {
		t.Fatalf("got %q %v", got, sure)
	}
	if got, sure := findDDNS(net.ParseIP("1.2.3.4")); got != "" || !sure {
		t.Fatalf("got %q %v for an address no name points at", got, sure)
	}
	// A failed lookup (not "no such name"): not sure, so the known name stays.
	certs.mu.Lock()
	certs.byName["broken.example.net"] = &certInfo{}
	certs.mu.Unlock()
	if got, sure := findDDNS(net.ParseIP("1.2.3.4")); got != "" || sure {
		t.Fatalf("got %q %v with a failed lookup", got, sure)
	}
}
