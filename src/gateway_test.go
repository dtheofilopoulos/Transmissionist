package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupDirs(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	varDir = filepath.Join(d, "var")
	targetDir = filepath.Join(d, "target")
	rootDir = filepath.Join(d, "root")
	os.MkdirAll(varDir, 0755)
	fails = &failTable{m: map[string][]time.Time{}}
	if err := loadConfig(); err != nil {
		t.Fatal(err)
	}
}

// A Transmission stand-in: echoes what it was sent.
func fakeTransmission(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead { // as Transmission 4 does
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		switch {
		case r.URL.Path == "/":
			http.Redirect(w, r, "http://"+r.Host+"/transmission/web/", http.StatusMovedPermanently)
		case r.URL.Path == "/transmission/web/vpn.json":
			w.Write([]byte(`{"from":"transmission"}`))
		case strings.HasPrefix(r.URL.Path, "/transmission/web/"):
			w.Write([]byte("stock web ui"))
		default:
			u, p, _ := r.BasicAuth()
			json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path, "user": u, "pass": p, "cookie": r.Header.Get("Cookie"), "dsm": r.Header.Get("X-Dsm-User") + r.Header.Get("X-Real-IP")})
		}
	}))
}

func TestTokenMatchesOldProxy(t *testing.T) {
	c := Config{LoginUser: "dio", Secret: strings.Repeat("ab", 32)}
	exp := time.Now().Add(time.Hour).Unix()
	payload := fmt.Sprintf("dio:%d", exp)
	// What proxy.py made: hmac(secret.encode(), payload, sha256).hexdigest()
	if !validToken(c, payload+"."+mac(c.Secret, payload)) {
		t.Fatal("old token refused")
	}
	if validToken(c, fmt.Sprintf("dio:%d", exp)+".00") || validToken(c, makeToken(Config{LoginUser: "x", Secret: c.Secret}, time.Hour)) {
		t.Fatal("bad token accepted")
	}
	if validToken(c, makeToken(c, -time.Second)) {
		t.Fatal("expired token accepted")
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !checkPassword(h, "correct horse") || checkPassword(h, "wrong") || checkPassword("garbage", "x") {
		t.Fatal("hash check wrong")
	}
}

func TestGateway(t *testing.T) {
	setupDirs(t)
	tr := fakeTransmission(t)
	defer tr.Close()
	h, _ := hashPassword("secret-pass")
	updateConfig(func(c *Config) error {
		c.LoginUser, c.LoginHash = "dio", h
		c.TransmissionURL, c.TransmissionUser, c.TransmissionPassword = tr.URL, "transmission", "trpw"
		c.VPNURL = tr.URL
		c.WebUI = false
		return nil
	})
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	get := func(p string, hdr ...string) (*http.Response, string) {
		req, _ := http.NewRequest("GET", srv.URL+p, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	post := func(p, body string) *http.Response {
		resp, err := cl.Post(srv.URL+p, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	if r, _ := get("/transmission/web/"); r.StatusCode != 302 || r.Header.Get("Location") != "/login" {
		t.Fatalf("not signed in: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	// The settings come back to the settings after signing in.
	if r, _ := get("/transmissionist/"); r.Header.Get("Location") != "/login?next=%2Ftransmissionist%2F" {
		t.Fatalf("settings redirect: %s", r.Header.Get("Location"))
	}
	if r := post("/transmission/rpc", "{}"); r.StatusCode != 401 {
		t.Fatalf("rpc without sign-in: %d", r.StatusCode)
	}
	// Other apps with Transmission's own login pass through; any other
	// Authorization header doesn't.
	if r, _ := get("/transmission/rpc", "Authorization", "Basic YTpi"); r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("wrong app login: %d", r.StatusCode)
	}
	if _, b := get("/transmission/rpc", "Authorization", "Basic dHJhbnNtaXNzaW9uOnRycHc="); !strings.Contains(b, `"user":"transmission"`) {
		t.Fatalf("own login: %s", b)
	}
	// Headers the NAS helper trusts from this machine never get through.
	if _, b := get("/vpn/sc/status?key=x", "X-Dsm-User", "admin"); strings.Contains(b, "admin") {
		t.Fatalf("X-Dsm header passed on: %s", b)
	}
	if r, _ := get("/vpn/sc/../status"); r.StatusCode != 400 {
		t.Fatalf("dot segment: %d", r.StatusCode)
	}
	fails.clear("127.0.0.1")
	// Shortcuts and widgets: passed on with no login added.
	if _, b := get("/vpn/sc/status?key=x"); !strings.Contains(b, `"user":""`) {
		t.Fatalf("key path: %s", b)
	}
	if r := post("/auth/login", `{"username":"dio","password":"nope"}`); r.StatusCode != 401 {
		t.Fatalf("wrong password: %d", r.StatusCode)
	}
	if r := post("/auth/login", `{"username":"dio","password":"secret-pass"}`); r.StatusCode != 200 {
		t.Fatalf("sign-in: %d", r.StatusCode)
	}
	if _, b := get("/transmission/rpc"); !strings.Contains(b, `"user":"transmission"`) || !strings.Contains(b, `"pass":"trpw"`) || strings.Contains(b, "tm_session") {
		t.Fatalf("login not added, or cookie passed on: %s", b)
	}
	if r, _ := get("/"); r.Header.Get("Location") != "/transmission/web/" {
		t.Fatalf("root: %s", r.Header.Get("Location"))
	}
	if r, _ := get("/auth/check"); r.StatusCode != 200 {
		t.Fatal("check")
	}
	// Settings: page and state.
	if r, b := get("/transmissionist/api/state"); r.StatusCode != 200 || !strings.Contains(b, `"user":"dio"`) || strings.Contains(b, "trpw") {
		t.Fatalf("state: %d %s", r.StatusCode, b)
	}
	// A change from another site is refused.
	req, _ := http.NewRequest("POST", srv.URL+"/transmissionist/api/subs", strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	if resp, _ := cl.Do(req); resp.StatusCode != 400 {
		t.Fatalf("cross-site change: %d", resp.StatusCode)
	}
	if r := post("/transmissionist/api/subs", `{"enabled":true,"keep":["el","xx"],"others":"tag","utf8":true}`); r.StatusCode != 200 {
		t.Fatalf("subs save: %d", r.StatusCode)
	}
	if k := currentConfig().Subs.Keep; len(k) != 1 || k[0] != "el" {
		t.Fatalf("keep: %v", k)
	}
	b, _ := os.ReadFile(subsCopyPath())
	if !strings.Contains(string(b), `"others": "tag"`) {
		t.Fatalf("copy for the script: %s", b)
	}

	// Rate limit: five wrong tries, then refused even with the right one.
	cl2 := &http.Client{}
	for i := 0; i < 5; i++ {
		resp, _ := cl2.Post(srv.URL+"/auth/login", "application/json", strings.NewReader(`{"username":"dio","password":"bad"}`))
		resp.Body.Close()
	}
	resp, _ := cl2.Post(srv.URL+"/auth/login", "application/json", strings.NewReader(`{"username":"dio","password":"secret-pass"}`))
	resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Fatalf("rate limit: %d", resp.StatusCode)
	}
}

func TestSetupFromHomeNetworkOnly(t *testing.T) {
	setupDirs(t)
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ := cl.Get(srv.URL + "/")
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/transmissionist/" {
		t.Fatalf("setup redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Through DSM's reverse proxy (from the internet): not offered.
	req, _ := http.NewRequest("GET", srv.URL+"/transmissionist/api/state", nil)
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	resp, _ = cl.Do(req)
	if resp.StatusCode != 401 {
		t.Fatalf("setup from outside: %d", resp.StatusCode)
	}
	// Before the first sign-in, nothing else of the settings is open.
	resp, _ = http.Get(srv.URL + "/transmissionist/api/state")
	if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), `"setup":true`) || strings.Contains(string(b), "transmission") {
		t.Fatalf("setup state: %s", b)
	}
	resp, _ = http.Post(srv.URL+"/transmissionist/api/subs", "application/json", strings.NewReader(`{}`))
	if resp.StatusCode != 403 {
		t.Fatalf("settings before setup: %d", resp.StatusCode)
	}
	// Without the setup code: refused.
	resp, _ = http.Post(srv.URL+"/transmissionist/api/login", "application/json", strings.NewReader(`{"username":"dio","password":"longenough1","setupCode":"0000-0000"}`))
	if resp.StatusCode != 403 {
		t.Fatalf("wrong setup code: %d", resp.StatusCode)
	}
	// A user name alone doesn't end setup (nobody could sign in).
	resp, _ = http.Post(srv.URL+"/transmissionist/api/login", "application/json", strings.NewReader(`{"username":"dio","setupCode":"`+setupCode()+`"}`))
	if resp.StatusCode != 400 || !inSetup() {
		t.Fatalf("no password: %d", resp.StatusCode)
	}
	// A name that wouldn't fit in the cookie.
	resp, _ = http.Post(srv.URL+"/transmissionist/api/login", "application/json", strings.NewReader(`{"username":"Διονύσης","password":"longenough1","setupCode":"`+setupCode()+`"}`))
	if resp.StatusCode != 400 {
		t.Fatalf("non-ASCII name: %d", resp.StatusCode)
	}
	resp, _ = http.Post(srv.URL+"/transmissionist/api/login", "application/json", strings.NewReader(`{"username":"dio","password":"longenough1","setupCode":"`+setupCode()+`"}`))
	if resp.StatusCode != 200 {
		t.Fatalf("first sign-in: %d", resp.StatusCode)
	}
	if _, err := os.Stat(setupCodePath()); err == nil {
		t.Fatal("setup code left behind")
	}
	if c := currentConfig(); c.LoginUser != "dio" || !checkPassword(c.LoginHash, "longenough1") {
		t.Fatal("not saved")
	}
	// Now a change needs the current password.
	resp, _ = http.Post(srv.URL+"/transmissionist/api/login", "application/json", strings.NewReader(`{"username":"x","password":"another-pass"}`))
	if resp.StatusCode != 401 {
		t.Fatalf("change without a session: %d", resp.StatusCode)
	}
}

func tgzOf(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for n, c := range files {
		tw.WriteHeader(&tar.Header{Name: "./" + n, Mode: 0644, Size: int64(len(c)), Typeflag: tar.TypeReg})
		tw.Write([]byte(c))
	}
	tw.WriteHeader(&tar.Header{Name: "../evil", Mode: 0644, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func TestWebUIServedFromOwnCopy(t *testing.T) {
	setupDirs(t)
	tr := fakeTransmission(t)
	defer tr.Close()
	h, _ := hashPassword("pw-123456")
	updateConfig(func(c *Config) error {
		c.LoginUser, c.LoginHash, c.TransmissionURL = "dio", h, tr.URL
		return nil
	})
	pkg := tgzOf(t, map[string]string{"index.html": "<title>Transmissionic</title>", "version.txt": "v1.9.1\n", "js/index.AbCdEf12.js": "js", "default.json": "{}"})
	if err := installWebUI(pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(varDir, "evil")); err == nil {
		t.Fatal("path outside the folder written")
	}
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar}
	resp, _ := cl.Post(srv.URL+"/auth/login", "application/json", strings.NewReader(`{"username":"dio","password":"pw-123456"}`))
	resp.Body.Close()
	read := func(p string) (string, string) {
		r, err := cl.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return string(b), r.Header.Get("Cache-Control")
	}
	if b, _ := read("/transmission/web/"); !strings.Contains(b, "Transmissionic") {
		t.Fatalf("index: %s", b)
	}
	if _, cc := read("/transmission/web/js/index.AbCdEf12.js"); !strings.Contains(cc, "immutable") {
		t.Fatalf("asset cache: %s", cc)
	}
	// vpn.json belongs to the NAS: Transmission's copy wins.
	if b, _ := read("/transmission/web/vpn.json"); !strings.Contains(b, "transmission") {
		t.Fatalf("vpn.json: %s", b)
	}
	// Not in the copy: Transmission's folder.
	if b, _ := read("/transmission/web/other.txt"); b != "stock web ui" {
		t.Fatalf("fallback: %s", b)
	}
	if b, _ := read("/vpn/webui"); !strings.Contains(b, `"installed":"v1.9.1"`) {
		t.Fatalf("webui state: %s", b)
	}
}

func TestImportFromRunSh(t *testing.T) {
	setupDirs(t)
	run := filepath.Join(t.TempDir(), "run.sh")
	os.WriteFile(run, []byte("#!/bin/sh\nLOGIN_USER=transmission LOGIN_PASSWORD='p a$s' LOGIN_SECRET='"+strings.Repeat("c", 64)+
		"' TRANSMISSION_USER='transmission' TRANSMISSION_PASSWORD=\"x%y\" LOGIN_PORT=9092 TRANSMISSION_URL=http://127.0.0.1:9091 nohup python3 proxy.py >> log 2>&1 &\n"), 0644)
	vals, err := readEnvAssignments(run)
	if err != nil {
		t.Fatal(err)
	}
	if vals["LOGIN_PASSWORD"] != "p a$s" || vals["TRANSMISSION_PASSWORD"] != "x%y" || vals["LOGIN_PORT"] != "9092" {
		t.Fatalf("%v", vals)
	}
	os.MkdirAll(rootDir, 0755)
	os.WriteFile(filepath.Join(rootDir, "import.env"), []byte("LOGIN_USER=transmission\nLOGIN_PASSWORD='p a$s'\nLOGIN_SECRET='"+strings.Repeat("c", 64)+"'\nTRANSMISSION_USER=transmission\nTRANSMISSION_PASSWORD='x%y'\nIMPORTED_FROM=/volume1/Public/Transmissionic/run.sh\n"), 0640)
	importSettings()
	c := currentConfig()
	if c.LoginUser != "transmission" || !checkPassword(c.LoginHash, "p a$s") || c.TransmissionPassword != "x%y" || c.ImportedFrom != "/volume1/Public/Transmissionic/run.sh" {
		t.Fatalf("%+v", c)
	}
	if c.Secret != strings.Repeat("c", 64) {
		t.Fatal("old sessions' secret not taken")
	}
	// Taken once: a changed password later isn't overwritten by it again.
	h, _ := hashPassword("newpass99")
	updateConfig(func(c *Config) error { c.LoginHash = h; return nil })
	importSettings()
	if !checkPassword(currentConfig().LoginHash, "newpass99") {
		t.Fatal("imported again")
	}
	// The wizard's file: read and deleted.
	os.WriteFile(filepath.Join(varDir, "import.env"), []byte("TRANSMISSION_USER=x\n"), 0600)
	importSettings()
	if _, err := os.Stat(filepath.Join(varDir, "import.env")); err == nil {
		t.Fatal("wizard's import.env with passwords left behind")
	}
}

func TestParallelGuessesCounted(t *testing.T) {
	setupDirs(t)
	h, _ := hashPassword("right-pass")
	updateConfig(func(c *Config) error { c.LoginUser, c.LoginHash = "dio", h; return nil })
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/auth/login", "application/json", strings.NewReader(`{"username":"dio","password":"wrong"}`))
			if err != nil {
				return
			}
			resp.Body.Close()
			mu.Lock()
			codes[resp.StatusCode]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[401] > maxFails || codes[429] < 20-maxFails {
		t.Fatalf("%v", codes)
	}
}

func TestNoSignInAtHome(t *testing.T) {
	setupDirs(t)
	h, _ := hashPassword("pw-123456")
	updateConfig(func(c *Config) error { c.LoginUser, c.LoginHash = "dio", h; return nil })
	cases := []struct {
		remote, host string
		hdr          string
		want         bool
	}{
		{"192.168.1.20:5000", "192.168.1.10:9092", "", true},
		{"192.168.1.20:5000", "diskstation:9092", "", true},
		{"192.168.1.20:5000", "nas.local:9092", "", true},
		{"10.0.0.5:5000", "10.0.0.2:9092", "", true},
		{"192.168.1.20:5000", "evil.example.com:9092", "", false}, // DNS rebinding
		{"192.168.1.20:5000", "8.8.8.8:9092", "", false},
		{"8.8.8.8:5000", "192.168.1.10:9092", "", false},       // from the internet
		{"127.0.0.1:5000", "192.168.1.10:9092", "", false},     // a tunnel or proxy on the NAS
		{"192.168.1.20:5000", "192.168.1.10:9092", "1", false}, // passed on by a proxy
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/transmission/web/", nil)
		r.RemoteAddr, r.Host = c.remote, c.host
		if c.hdr != "" {
			r.Header.Set("X-Forwarded-For", "8.8.8.8")
		}
		if got := atHome(r); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
	updateConfig(func(c *Config) error { c.HomeNoLogin = false; return nil })
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr, r.Host = "192.168.1.20:5000", "192.168.1.10:9092"
	if atHome(r) {
		t.Error("switched off, still let in")
	}
}

// At home no sign-in is asked; a page of another website still can't use
// Transmission or the VPN through here.
func TestHomeRefusesOtherSites(t *testing.T) {
	r := httptest.NewRequest("POST", "http://192.168.1.10:9092/vpn/state", nil)
	r.RemoteAddr = "192.168.1.20:5000"
	r.Header.Set("Origin", "http://evil.example")
	if !fromOtherSite(r) {
		t.Fatal("foreign Origin let in")
	}
	r.Header.Set("Origin", "http://192.168.1.10:9092")
	if fromOtherSite(r) {
		t.Fatal("own page refused")
	}
	r.Header.Del("Origin")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if !fromOtherSite(r) {
		t.Fatal("cross-site let in")
	}
	g := httptest.NewRequest("GET", "http://192.168.1.10:9092/transmission/web/", nil)
	g.Header.Set("Sec-Fetch-Site", "same-site")
	g.Header.Set("Sec-Fetch-Mode", "navigate")
	g.Header.Set("Sec-Fetch-Dest", "document")
	if fromOtherSite(g) {
		t.Fatal("a link from DSM refused")
	}
	g.Header.Set("Sec-Fetch-Dest", "iframe")
	if !fromOtherSite(g) {
		t.Fatal("framed by another site let in")
	}
}

func TestPublicWebUIFiles(t *testing.T) {
	for p, want := range map[string]bool{
		"/transmission/web/manifest.json":                     true,
		"/transmission/web/assets/icon/icon-192.png":          true,
		"/transmission/web/assets/splash/splash-1-2-dark.png": true,
		"/transmission/web/index.html":                        false,
		"/transmission/web/assets/icon/../../default.json":    false,
		"/transmission/web/assets/splash/x.json":              false,
		"/transmission/web/vpn.json":                          false,
	} {
		if publicWebUIFile(p) != want {
			t.Errorf("%s: want %v", p, want)
		}
	}
}
