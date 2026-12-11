package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestDetectArr(t *testing.T) {
	setupDirs(t)
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/radarr/", http.StatusFound)
			return
		}
		w.Write([]byte("<html><head><title>Radarr</title></head></html>"))
	}))
	defer radarr.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<title>Something else</title>")) }))
	defer other.Close()
	port := func(s *httptest.Server) int {
		_, p, _ := net.SplitHostPort(s.Listener.Addr().String())
		n, _ := strconv.Atoi(p)
		return n
	}

	procRoot = t.TempDir()
	defer func() { procRoot = "/proc" }()
	os.MkdirAll(filepath.Join(procRoot, "123"), 0755)
	os.WriteFile(filepath.Join(procRoot, "123", "comm"), []byte("Radarr\n"), 0644)
	os.WriteFile(filepath.Join(procRoot, "123", "cmdline"), []byte("/volume1/@appstore/radarr/share/Radarr/Radarr\x00-nobrowser\x00"), 0644)
	os.MkdirAll(filepath.Join(procRoot, "net"), 0755)
	tcp := "  sl  local_address rem_address   st\n"
	for i, p := range []int{port(other), port(radarr)} {
		tcp += fmt.Sprintf("   %d: 0100007F:%04X 00000000:0000 0A 0 0\n", i, p)
	}
	os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcp), 0644)

	detectLast = nil
	got := detectArr()
	if !got["radarr"].Running || got["radarr"].URL != fmt.Sprintf("http://127.0.0.1:%d/radarr", port(radarr)) {
		t.Fatalf("radarr: %+v", got["radarr"])
	}
	if got["sonarr"].Running {
		t.Fatal("sonarr isn't running")
	}
	if s := arrState(ArrConn{}, got["sonarr"]); s["show"] != false {
		t.Fatal("sonarr shown though not found or set up")
	}
	if s := arrState(ArrConn{URL: "http://x", Key: "k"}, arrFound{}); s["show"] != true {
		t.Fatal("set-up app hidden")
	}
}
