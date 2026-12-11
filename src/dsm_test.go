package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSMWindow(t *testing.T) {
	setupDirs(t)
	writeCGIKey()
	groupFile = filepath.Join(t.TempDir(), "group")
	os.WriteFile(groupFile, []byte("users:x:100:\nadministrators:x:101:admin,dio\n"), 0644)
	defer func() { groupFile = "/etc/group" }()
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	get := func(user, key string) int {
		// In setup mode a bare state answer is open to the local network; a
		// full one (with the gateway section) means signed in.
		req, _ := http.NewRequest("GET", srv.URL+"/transmissionist/api/state", nil)
		req.Header.Set("X-Dsm-User", user)
		req.Header.Set("X-Tm-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 200 && !strings.Contains(string(b), `"gateway"`) {
			return 401
		}
		return resp.StatusCode
	}
	// Even before a sign-in exists, a DSM administrator gets the full settings.
	if c := get("dio", cgiKey()); c != 200 {
		t.Fatalf("admin: %d", c)
	}
	if c := get("guest", cgiKey()); c == 200 {
		t.Fatal("non-admin let in")
	}
	if c := get("dio", "wrong"); c == 200 {
		t.Fatal("wrong key let in")
	}
	// The first sign-in set from DSM's window needs no setup code.
	req, _ := http.NewRequest("POST", srv.URL+"/transmissionist/api/login", strings.NewReader(`{"username":"dio","password":"longenough1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Dsm-User", "dio")
	req.Header.Set("X-Tm-Key", cgiKey())
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != 200 || inSetup() {
		t.Fatalf("sign-in from DSM: %d", resp.StatusCode)
	}
}
