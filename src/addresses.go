package main

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// Addresses: where the web UI is, at home and away.
//
//   - Away: <QuickConnect ID>.direct.quickconnect.to, the ID read from the
//     QuickConnect certificate (nothing set by hand).
//   - Home: Synology's name for this NAS's own address,
//     <192-168-1-10>.<ID>.direct.quickconnect.to, which points straight at
//     it and has HTTPS with the same certificate; the plain address over
//     http when the certificate doesn't name it.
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
	if id != "" {
		host := id + qcDirect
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
