package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed web/settings.html
var settingsPage []byte

// ---- The subtitle script's two calls ----------------------------------------

// From this NAS or the home network only (a Radarr container's address is a
// private one): neither call holds anything secret, but they're not for the
// internet.
func fromLocalNetwork(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("X-Real-IP") == ""
	}
	return ip.IsPrivate()
}

type subsRun struct {
	At    time.Time `json:"at"`
	Video string    `json:"video"`
	Lines []string  `json:"lines"`
}

var (
	runsMu sync.Mutex
	runs   []subsRun
)

func subsLogPath() string { return filepath.Join(varDir, "subs.json") }

func loadRuns() {
	b, err := os.ReadFile(subsLogPath())
	if err != nil {
		return
	}
	runsMu.Lock()
	json.Unmarshal(b, &runs)
	runsMu.Unlock()
}

func addRun(r subsRun) {
	runsMu.Lock()
	runs = append(runs, r)
	if len(runs) > 50 {
		runs = runs[len(runs)-50:]
	}
	b, _ := json.Marshal(runs)
	runsMu.Unlock()
	writeFileAtomic(subsLogPath(), b, 0640)
}

func recentRuns() []subsRun {
	runsMu.Lock()
	defer runsMu.Unlock()
	out := make([]subsRun, len(runs))
	for i := range runs {
		out[len(runs)-1-i] = runs[i]
	}
	return out
}

func hookAPI(w http.ResponseWriter, r *http.Request) {
	if !fromLocalNetwork(r) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	switch r.URL.Path {
	case "/transmissionist/hook/notify", "/transmissionist/hook/push-import", "/transmissionist/hook/hello":
		notifyHook(w, r)
		return
	case "/transmissionist/hook/config":
		c := currentConfig()
		writeJSON(w, 200, hookConfig{c.Subs, c.Port})
	case "/transmissionist/hook/report":
		if r.Method != http.MethodPost {
			writeJSON(w, 405, nil)
			return
		}
		var in struct {
			Video string   `json:"video"`
			Lines []string `json:"lines"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&in); err != nil {
			writeJSON(w, 400, nil)
			return
		}
		if len(in.Lines) > 100 {
			in.Lines = in.Lines[:100]
		}
		for i := range in.Lines {
			in.Lines[i] = trimLine(in.Lines[i], 300)
		}
		addRun(subsRun{At: time.Now(), Video: trimLine(in.Video, 300), Lines: in.Lines})
		log.Printf("subtitles for %s: %d change(s)", filepath.Base(in.Video), len(in.Lines))
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeJSON(w, 404, nil)
	}
}

func trimLine(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// ---- The settings page --------------------------------------------------------

// sameOrigin: a change only from this page (the cookie is SameSite=Lax, and
// a JSON body can't be sent by another site without CORS).
func sameOrigin(r *http.Request) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func settingsHandler(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/transmissionist" {
		http.Redirect(w, r, "/transmissionist/", http.StatusFound)
		return
	}
	if p == "/transmissionist/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		w.Write(settingsPage)
		return
	}
	if inSetup() && !fromDSMWindow(r) {
		// Before the first sign-in: only the page and setting the sign-in.
		if r.Method == http.MethodGet && p == "/transmissionist/api/state" {
			writeJSON(w, 200, map[string]any{"setup": true, "version": version})
			return
		}
		if p != "/transmissionist/api/login" {
			writeJSON(w, 403, map[string]string{"error": "Set the sign-in first."})
			return
		}
	}
	if r.Method == http.MethodGet && p == "/transmissionist/api/state" {
		writeJSON(w, 200, stateJSON(r))
		return
	}
	if strings.HasPrefix(p, "/transmissionist/api/passkeys") {
		passkeySettingsAPI(w, r, p)
		return
	}
	if r.Method == http.MethodGet && p == "/transmissionist/api/disk" {
		diskAPI(w, r)
		return
	}
	if r.Method == http.MethodGet && p == "/transmissionist/api/media" {
		mediaAPI(w, r)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(p, "/transmissionist/api/poster/") {
		posterAPI(w, r, p)
		return
	}
	if r.Method == http.MethodGet && p == "/transmissionist/api/live" {
		liveHandler(w, r)
		return
	}
	if r.Method == http.MethodGet && p == "/transmissionist/api/addresses" {
		writeJSON(w, 200, currentAddresses())
		return
	}
	if r.Method != http.MethodPost || !sameOrigin(r) {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	if p == "/transmissionist/api/push" || strings.HasPrefix(p, "/transmissionist/api/push/") {
		pushAPI(w, r, p, body)
		return
	}
	switch p {
	case "/transmissionist/api/login":
		var in struct {
			Username, Password, Current string
			SetupCode                   string `json:"setupCode"`
		}
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		in.Username = strings.TrimSpace(in.Username)
		if !validUserName(in.Username) {
			writeJSON(w, 400, map[string]string{"error": "Use 1 to 64 letters a–z, digits and . _ @ - for the user name."})
			return
		}
		c := currentConfig()
		if inSetup() && !fromDSMWindow(r) {
			ip := clientIP(r)
			if !fails.reserve(ip) {
				writeJSON(w, 429, map[string]string{"error": "Too many tries. Wait a few minutes."})
				return
			}
			if !hmacEqual(strings.ToUpper(strings.TrimSpace(in.SetupCode)), setupCode()) {
				writeJSON(w, 403, map[string]string{"error": "The setup code isn't right. It is in Package Center → Transmissionist → View log."})
				return
			}
			fails.release(ip)
			if in.Password == "" {
				writeJSON(w, 400, map[string]string{"error": "Choose a password."})
				return
			}
		}
		if inSetup() && in.Password == "" {
			writeJSON(w, 400, map[string]string{"error": "Choose a password."})
			return
		}
		if !inSetup() && !atHome(r) && !fromDSMWindow(r) && (in.Password != "" || in.Username != c.LoginUser) {
			if !checkPasswordLimited(c.LoginHash, in.Current) {
				writeJSON(w, 403, map[string]string{"error": "The current password isn't right."})
				return
			}
		}
		if in.Password != "" && len(in.Password) < 8 {
			writeJSON(w, 400, map[string]string{"error": "Use at least 8 characters for the password."})
			return
		}
		var h string
		if in.Password != "" {
			if h, err = hashPassword(in.Password); err != nil {
				writeJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
		}
		c, err := updateConfig(func(c *Config) error {
			c.LoginUser = in.Username
			if h != "" {
				c.LoginHash = h
				c.Secret = randomHex(32) // a new password signs out everywhere else
			}
			return nil
		})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// This browser stays signed in.
		setSession(w, r, makeToken(c, time.Duration(c.SessionHours)*time.Hour), 0)
		os.Remove(setupCodePath())
		log.Printf("sign-in settings changed")
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/home":
		var in struct {
			HomeNoLogin bool `json:"homeNoLogin"`
		}
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		if _, err := updateConfig(func(c *Config) error { c.HomeNoLogin = in.HomeNoLogin; return nil }); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/send-key":
		var in struct {
			On bool `json:"on"`
		}
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		key := ""
		if in.On {
			key = newSendKey() // a new one each time: the old one stops working
		}
		if _, err := updateConfig(func(c *Config) error { c.SendKey = key; return nil }); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": key})
	case "/transmissionist/api/signout-everywhere":
		c, err := updateConfig(func(c *Config) error { c.Secret = randomHex(32); return nil })
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		setSession(w, r, makeToken(c, time.Duration(c.SessionHours)*time.Hour), 0)
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/transmission":
		var in struct {
			URL, User, Password string
			KeepPassword        bool `json:"keepPassword"`
		}
		if json.Unmarshal(body, &in) != nil || !strings.HasPrefix(in.URL, "http") {
			writeJSON(w, 400, map[string]string{"error": "Enter Transmission's address, like http://127.0.0.1:9091."})
			return
		}
		if in.KeepPassword && hostOf(in.URL) != hostOf(currentConfig().TransmissionURL) {
			writeJSON(w, 400, map[string]string{"error": "The address changed to another machine: enter the password again."})
			return
		}
		_, err := updateConfig(func(c *Config) error {
			c.TransmissionURL, c.TransmissionUser = in.URL, in.User
			if !in.KeepPassword {
				c.TransmissionPassword = in.Password
			}
			return nil
		})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "test": testTransmission()})
	case "/transmissionist/api/test":
		writeJSON(w, 200, map[string]any{"test": testTransmission()})
	case "/transmissionist/api/subs":
		var in SubsConfig
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		var keep []string
		for _, l := range in.Keep {
			if _, ok := langByCode[l]; ok {
				keep = append(keep, l)
			}
		}
		in.Keep = keep
		if _, err := updateConfig(func(c *Config) error { c.Subs = in; return nil }); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/arr":
		var in struct {
			Kind, URL, Key string
		}
		if json.Unmarshal(body, &in) != nil || (in.Kind != "radarr" && in.Kind != "sonarr") {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		c, err := updateConfig(func(c *Config) error {
			conn := &c.Radarr
			if in.Kind == "sonarr" {
				conn = &c.Sonarr
			}
			newURL := strings.TrimRight(strings.TrimSpace(in.URL), "/")
			if in.Key == "" && hostOf(newURL) != hostOf(conn.URL) {
				return errNewHost
			}
			conn.URL = newURL
			if in.Key != "" {
				conn.Key = strings.TrimSpace(in.Key)
			}
			return nil
		})
		if errors.Is(err, errNewHost) {
			writeJSON(w, 400, map[string]string{"error": "The address changed to another machine: enter the API key again."})
			return
		}
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		conn, name := c.Radarr, "Radarr"
		if in.Kind == "sonarr" {
			conn, name = c.Sonarr, "Sonarr"
		}
		msg, err := connectArr(name, conn)
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": name + ": " + err.Error()})
			return
		}
		log.Printf("%s: %s", name, msg)
		writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
	case "/transmissionist/api/webui":
		var in struct {
			Enabled, Auto bool
			Update        bool
		}
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		if in.Update {
			if err := webui.start(true); err != nil {
				writeJSON(w, 409, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, 202, map[string]bool{"ok": true})
			return
		}
		if _, err := updateConfig(func(c *Config) error { c.WebUI, c.WebUIAuto = in.Enabled, in.Auto; return nil }); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/port":
		var in struct {
			Port  int
			HTTPS bool
		}
		if json.Unmarshal(body, &in) != nil || in.Port < 1024 || in.Port > 65535 {
			writeJSON(w, 400, map[string]string{"error": "Choose a port from 1024 to 65535."})
			return
		}
		old := currentConfig()
		if in.Port != old.Port {
			// Taken by another program: refused now, rather than this page
			// (and the DSM window) left with nowhere to open.
			l, err := net.Listen("tcp", fmt.Sprintf(":%d", in.Port))
			if err != nil {
				writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("Port %d is in use by another program on the NAS: choose another.", in.Port)})
				return
			}
			l.Close()
		}
		if _, err := updateConfig(func(c *Config) error {
			c.Port = in.Port
			c.TLS = map[bool]string{true: "auto", false: "off"}[in.HTTPS]
			return nil
		}); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		if old.Port != in.Port || old.TLS != currentConfig().TLS {
			go func() { time.Sleep(500 * time.Millisecond); portChanged.Fire() }()
		}
	case "/transmissionist/api/imported-done":
		// The old run.sh had the session secret in plain text: a new one,
		// and this browser stays signed in.
		c, _ := updateConfig(func(c *Config) error { c.ImportedFrom = ""; c.Secret = randomHex(32); return nil })
		setSession(w, r, makeToken(c, time.Duration(c.SessionHours)*time.Hour), 0)
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeJSON(w, 404, map[string]string{"error": "not_found"})
	}
}

var errNewHost = errors.New("new host")

// arrState: shown when it runs on this NAS or is set up already; the
// address found is offered when none was set by hand.
func arrState(conn ArrConn, f arrFound) map[string]any {
	url := conn.URL
	if f.URL != "" && (conn.Key == "" || url == "") {
		url = f.URL
	}
	return map[string]any{"show": f.Running || conn.Key != "", "running": f.Running, "url": url, "hasKey": conn.Key != "", "keyHint": keyHint(conn.Key)}
}

// keyHint: the last four characters of a saved API key, so it can be
// recognised without being shown.
func keyHint(k string) string {
	if len(k) < 12 {
		return ""
	}
	return k[len(k)-4:]
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(p.Host)
}

// validUserName: what fits in the session cookie as it is.
func validUserName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._@-", r)) {
			return false
		}
	}
	return true
}

// testTransmission asks Transmission for its version with the saved login.
func testTransmission() map[string]any {
	c := currentConfig()
	call := func(sid string) (*http.Response, []byte, error) {
		req, err := http.NewRequest("POST", c.TransmissionURL+"/transmission/rpc", bytes.NewReader([]byte(`{"method":"session-get","arguments":{"fields":["version"]}}`)))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if sid != "" {
			req.Header.Set("X-Transmission-Session-Id", sid)
		}
		if c.TransmissionUser != "" || c.TransmissionPassword != "" {
			req.SetBasicAuth(c.TransmissionUser, c.TransmissionPassword)
		}
		cl := &http.Client{Transport: backendTransport, Timeout: 10 * time.Second}
		resp, err := cl.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return resp, b, nil
	}
	resp, b, err := call("")
	if err == nil && resp.StatusCode == 409 {
		resp, b, err = call(resp.Header.Get("X-Transmission-Session-Id"))
	}
	switch {
	case err != nil:
		return map[string]any{"ok": false, "text": "Transmission doesn't answer at " + c.TransmissionURL + "."}
	case resp.StatusCode == 401:
		return map[string]any{"ok": false, "text": "Transmission refused the user name or password."}
	case resp.StatusCode == 403 || resp.StatusCode == 421:
		why := strings.ToLower(string(b))
		text := fmt.Sprintf("Transmission answered HTTP %d.", resp.StatusCode)
		switch {
		case resp.StatusCode == 421:
			text = "Transmission refuses this address name: its rpc-host-whitelist doesn't include it."
		case strings.Contains(why, "unauthorized ip") || strings.Contains(why, "whitelist"):
			text = "Transmission refuses requests from this address: its rpc-whitelist doesn't include it."
		case strings.Contains(why, "too many") || strings.Contains(why, "unsuccessful login"):
			return map[string]any{"ok": false, "text": "Transmission has locked out logins after too many wrong passwords.",
				"hint": "Correct Transmission's password below, then restart Transmission in Package Center to lift the lock."}
		case strings.Contains(why, "unauthorized user"):
			text = "Transmission refused the user name or password."
		}
		hint := ""
		if strings.Contains(text, "rpc-whitelist") {
			hint = "Add 127.0.0.1 to Transmission's rpc-whitelist, or use the address it accepts below."
			if u, err := url.Parse(c.TransmissionURL); err == nil && u.Hostname() != "127.0.0.1" {
				hint = "Saved address: " + c.TransmissionURL + ". On this NAS, http://127.0.0.1:" + firstOf(u.Port(), "9091") + " usually works: enter it below."
			}
		}
		return map[string]any{"ok": false, "text": text, "hint": hint}
	case resp.StatusCode != 200:
		return map[string]any{"ok": false, "text": fmt.Sprintf("Transmission answered HTTP %d.", resp.StatusCode)}
	}
	var out struct {
		Arguments struct {
			Version string `json:"version"`
		} `json:"arguments"`
	}
	json.Unmarshal(b, &out)
	return map[string]any{"ok": true, "text": "Transmission " + strings.Fields(out.Arguments.Version + " ")[0] + " answers."}
}

func stateJSON(r *http.Request) map[string]any {
	c := currentConfig()
	listening, listenErr, https := gw.status()
	langs := make([]map[string]string, 0, len(languages))
	for _, l := range languages {
		langs = append(langs, map[string]string{"code": l.Code, "name": l.Name, "native": l.Native})
	}
	var cert any
	if s := certs.summary(); s != nil {
		cert = s
	}
	_, certErr := os.Stat(filepath.Join(rootDir, "certs"))
	found := detectArr()
	return map[string]any{
		"version": version,
		"login":   map[string]any{"user": c.LoginUser, "sessionHours": c.SessionHours, "rememberDays": c.RememberDays, "homeNoLogin": c.HomeNoLogin, "atHome": atHome(r) || fromDSMWindow(r)},
		"gateway": map[string]any{
			"port": c.Port, "https": c.TLS != "off", "listening": listening, "error": listenErr,
			"httpsNow": https, "cert": cert, "rootTask": certErr == nil, "addresses": currentAddresses(),
		},
		"transmission": map[string]any{"url": c.TransmissionURL, "user": c.TransmissionUser, "hasPassword": c.TransmissionPassword != ""},
		"webui": map[string]any{
			"enabled": c.WebUI, "auto": c.WebUIAuto, "served": webuiServed(), "state": webui.state(),
		},
		"subs":         c.Subs,
		"languages":    langs,
		"script":       hookScriptPath(),
		"radarr":       arrState(c.Radarr, found["radarr"]),
		"sonarr":       arrState(c.Sonarr, found["sonarr"]),
		"runs":         recentRuns(),
		"push":         map[string]any{"devices": push.Count(), "downloads": c.PushDownloads, "nordvpn": nordvpnHandsOver()},
		"sendKey":      c.SendKey,
		"importedFrom": c.ImportedFrom,
	}
}
