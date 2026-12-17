package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendToNAS(t *testing.T) {
	setupDirs(t)
	saved := linkAllowed
	linkAllowed = func(net.IP) bool { return true }
	defer func() { linkAllowed = saved }()
	var got map[string]any
	tr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Transmission-Session-Id") != "s" {
			w.Header().Set("X-Transmission-Session-Id", "s")
			w.WriteHeader(409)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var q struct {
			Arguments map[string]any `json:"arguments"`
		}
		json.Unmarshal(b, &q)
		got = q.Arguments
		w.Write([]byte(`{"result":"success","arguments":{"torrent-added":{"name":"Arrival.2016"}}}`))
	}))
	defer tr.Close()
	updateConfig(func(c *Config) error { c.TransmissionURL = tr.URL; c.SendKey = "secret-key"; return nil })
	send := func(key, body, remote string) (int, string) {
		r := httptest.NewRequest("POST", "/transmissionist/send", strings.NewReader(body))
		r.RemoteAddr = remote
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		sendHandler(w, r)
		return w.Code, w.Body.String()
	}
	if c, _ := send("wrong", `{"link":"magnet:?xt=urn:btih:abc"}`, "192.168.1.5:1"); c != 401 {
		t.Fatalf("wrong key: %d", c)
	}
	if c, b := send("secret-key", `Look at this: magnet:?xt=urn:btih:abc&dn=x and more`, "192.168.1.5:1"); c != 200 || got["filename"] != "magnet:?xt=urn:btih:abc&dn=x" || !strings.Contains(b, "Arrival") {
		t.Fatalf("magnet in text: %d %s %v", c, b, got)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a.torrent" {
			w.Write([]byte("d8:announce3:x:y4:infod4:name1:aee"))
			return
		}
		w.Write([]byte(`<a href="magnet:?xt=urn:btih:def&amp;dn=y">get</a>`))
	}))
	defer page.Close()
	if c, _ := send("secret-key", `{"link":"`+page.URL+`/a.torrent"}`, "192.168.1.5:1"); c != 200 || got["metainfo"] == nil {
		t.Fatalf("link to a .torrent: %d %v", c, got)
	}
	if c, _ := send("secret-key", page.URL+"/page", "192.168.1.5:1"); c != 200 || got["filename"] != "magnet:?xt=urn:btih:def&dn=y" {
		t.Fatalf("page with a magnet link: %d %v", c, got)
	}
	if c, _ := send("secret-key", "d8:announce3:x:y4:infod4:name1:aee", "192.168.1.5:1"); c != 200 || got["metainfo"] == nil {
		t.Fatalf("torrent file: %d %v", c, got)
	}
	if c, _ := send("secret-key", "hello", "192.168.1.5:1"); c != 400 {
		t.Fatalf("nothing usable: %d", c)
	}
	if c, _ := send("secret-key", `{"link":"magnet:?xt=urn:btih:abc"}`, "203.0.113.9:1"); c != 403 {
		t.Fatalf("over plain http from outside: %d", c)
	}
	updateConfig(func(c *Config) error { c.SendKey = ""; return nil })
	if c, _ := send("secret-key", `{"link":"magnet:?xt=urn:btih:abc"}`, "192.168.1.5:1"); c != 404 {
		t.Fatalf("turned off: %d", c)
	}
}

func TestSharedLinksStayOnTheInternet(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "192.168.1.1", "10.0.0.5", "169.254.1.1", "100.64.0.1", "::1", "0.0.0.0"} {
		if publicAddr(net.ParseIP(a)) {
			t.Errorf("%s allowed", a)
		}
	}
	if !publicAddr(net.ParseIP("1.1.1.1")) {
		t.Error("1.1.1.1 refused")
	}
	if _, err := fetchLink("http://127.0.0.1:1/x"); err == nil {
		t.Error("loopback fetched")
	}
}
