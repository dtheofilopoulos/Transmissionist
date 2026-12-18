package main

import (
	"bufio"
	"crypto/hmac"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/login.html
var loginPage []byte

//go:embed web/icon.svg
var iconSVG []byte

// Transmissionic's logo, for the sign-in page in front of it.
//
//go:embed web/transmissionic.svg
var transmissionicSVG []byte

// Manrope, the typeface Transmissionic uses (SIL Open Font License).
//
//go:embed web/manrope.woff2
var manropeWOFF2 []byte

//go:embed web/manrope-greek.woff2
var manropeGreekWOFF2 []byte

const cookieName = "tm_session"

// Paths the NAS helper (NordVPN Transmission) checks itself with the key in
// their address: Siri Shortcuts and widgets can't use the sign-in page.
var keyPaths = []string{"/vpn/sc/", "/vpn/widget"}

// ---- One port for HTTP and HTTPS -----------------------------------------

// sniffListener hands out connections that start with a TLS handshake as
// HTTPS and everything else as plain HTTP, so http:// and https:// both
// work on the same port. Each new connection is looked at in its own
// goroutine, so a client that says nothing holds up no one else.
type sniffListener struct {
	net.Listener
	tlsConf func() *tls.Config
	once    sync.Once
	ready   chan net.Conn
	errc    chan error
	closed  chan struct{}
	cOnce   sync.Once
	slots   chan struct{}
	perIP   ipCount
}

const (
	maxConns      = 256
	maxConnsPerIP = 48
)

// ipCount: open connections per address.
type ipCount struct {
	mu sync.Mutex
	m  map[string]int
}

func (c *ipCount) take(ip string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]int{}
	}
	if c.m[ip] >= maxConnsPerIP && !net.ParseIP(ip).IsLoopback() {
		return false
	}
	c.m[ip]++
	return true
}

func (c *ipCount) give(ip string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m[ip]--; c.m[ip] <= 0 {
		delete(c.m, ip)
	}
}

func remoteIP(c net.Conn) string {
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return host
}

// slotConn gives its place back when closed.
type slotConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *slotConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

func (l *sniffListener) Close() error {
	l.once.Do(l.start)
	l.cOnce.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

func (l *sniffListener) hand(c net.Conn) {
	select {
	case l.ready <- c:
	case <-l.closed:
		c.Close()
	}
}

type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func (l *sniffListener) start() {
	l.ready = make(chan net.Conn)
	l.errc = make(chan error, 1)
	l.closed = make(chan struct{})
	l.slots = make(chan struct{}, maxConns)
	go func() {
		for {
			c, err := l.Listener.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					l.errc <- err
					return
				}
				// Out of file handles and the like: wait and go on, rather
				// than stopping for good.
				time.Sleep(200 * time.Millisecond)
				continue
			}
			// One address may hold only so many: one client can't take
			// every place.
			ip := remoteIP(c)
			if !l.perIP.take(ip) {
				c.Close()
				continue
			}
			// At most this many connections at once; more wait their turn.
			select {
			case l.slots <- struct{}{}:
			case <-l.closed:
				l.perIP.give(ip)
				c.Close()
				l.errc <- net.ErrClosed
				return
			}
			c = &slotConn{Conn: c, release: func() { <-l.slots; l.perIP.give(ip) }}
			go func(c net.Conn) {
				conf := l.tlsConf()
				if conf == nil {
					l.hand(c)
					return
				}
				c.SetReadDeadline(time.Now().Add(10 * time.Second))
				br := bufio.NewReader(c)
				first, err := br.Peek(1)
				c.SetReadDeadline(time.Time{})
				if err != nil {
					c.Close()
					return
				}
				pc := &peekConn{Conn: c, r: br}
				if first[0] == 0x16 {
					l.hand(tls.Server(pc, conf))
				} else {
					l.hand(pc)
				}
			}(c)
		}
	}()
}

func (l *sniffListener) Accept() (net.Conn, error) {
	l.once.Do(l.start)
	select {
	case c := <-l.ready:
		return c, nil
	case err := <-l.errc:
		l.errc <- err
		return nil, err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// ---- The gateway ----------------------------------------------------------

type gateway struct {
	mu        sync.Mutex
	listening bool
	listenErr string
	https     bool
}

var gw = &gateway{}

func (g *gateway) status() (bool, string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.listening, g.listenErr, g.https
}

// run listens on the configured port, and keeps trying while another
// program (the old run.sh, say) holds it.
func (g *gateway) run(stop <-chan struct{}) {
	for {
		c := currentConfig()
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", c.Port))
		if err != nil {
			g.mu.Lock()
			prev := g.listenErr
			g.listening = false
			if errors.Is(err, errAddrInUse) || strings.Contains(err.Error(), "address already in use") {
				g.listenErr = fmt.Sprintf("Port %d is in use by another program", c.Port)
			} else {
				g.listenErr = err.Error()
			}
			msg := g.listenErr
			first := msg != prev // said once, not every 15 seconds
			g.mu.Unlock()
			if first {
				log.Printf("can't listen on %d: %s; trying again every 15 seconds", c.Port, msg)
			}
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Second):
			}
			continue
		}
		certs.refresh(true)
		withTLS := c.TLS != "off" && certs.available()
		g.mu.Lock()
		g.listening, g.listenErr, g.https = true, "", withTLS
		g.mu.Unlock()
		if withTLS {
			log.Printf("listening on :%d (HTTP and HTTPS), Transmission at %s", c.Port, c.TransmissionURL)
		} else {
			log.Printf("listening on :%d (HTTP only: no certificate yet), Transmission at %s", c.Port, c.TransmissionURL)
		}
		sl := &sniffListener{Listener: ln, tlsConf: func() *tls.Config {
			cc := currentConfig()
			if cc.TLS == "off" || !certs.available() {
				return nil
			}
			return certs.tlsConfig()
		}}
		srv := &http.Server{
			Handler:           http.HandlerFunc(handle),
			ReadHeaderTimeout: 30 * time.Second,
			ReadTimeout:       10 * time.Minute, // a large .torrent upload fits easily
			WriteTimeout:      10 * time.Minute, // a client that stops reading lets go of its place
			IdleTimeout:       120 * time.Second,
			ErrorLog:          log.New(io.Discard, "", 0), // scanners' broken requests are normal
		}
		restart := make(chan struct{})
		portChanged.Store(restart)
		done := make(chan error, 1)
		go func() { done <- srv.Serve(sl) }()
		select {
		case <-stop:
			srv.Close()
			return
		case <-restart:
			log.Printf("port or HTTPS setting changed: listening again")
			srv.Close()
			<-done
		case err := <-done:
			log.Printf("server stopped: %v; starting again", err)
			time.Sleep(2 * time.Second)
		}
		g.mu.Lock()
		g.listening = false
		g.mu.Unlock()
	}
}

var errAddrInUse = errors.New("address in use")

type chanBox struct {
	mu sync.Mutex
	ch chan struct{}
}

func (b *chanBox) Store(c chan struct{}) { b.mu.Lock(); b.ch = c; b.mu.Unlock() }

// Fire asks the listener to start again (a changed port or HTTPS setting).
func (b *chanBox) Fire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

var portChanged = &chanBox{}

// ---- Requests --------------------------------------------------------------

// inSetup: no sign-in yet. The settings page then opens from the home
// network, and setting the first sign-in needs the setup code from the log.
func inSetup() bool {
	c := currentConfig()
	return c.LoginUser == "" || c.LoginHash == ""
}

func setupCodePath() string { return filepath.Join(varDir, "setup-code") }

// setupCode: made once and written to the log and var/setup-code, which
// only the NAS's administrators can read.
func setupCode() string {
	if b, err := os.ReadFile(setupCodePath()); err == nil && len(strings.TrimSpace(string(b))) >= 8 {
		return strings.TrimSpace(string(b))
	}
	raw := strings.ToUpper(randomHex(4))
	code := raw[:4] + "-" + raw[4:]
	writeFileAtomic(setupCodePath(), []byte(code+"\n"), 0600)
	return code
}

// loginURL: the sign-in page, which comes back here afterwards (the DSM
// menu opens the settings; they shouldn't turn into Transmissionic).
func loginURL(r *http.Request) string {
	p := r.URL.Path
	if p == "" || p == "/" || strings.HasPrefix(p, "/transmission/web") {
		return "/login"
	}
	return "/login?next=" + url.QueryEscape(p)
}

func isHTTPS(r *http.Request) bool {
	// X-Forwarded-Proto only from DSM's reverse proxy on this NAS.
	return r.TLS != nil || isLoopback(r.RemoteAddr) && r.Header.Get("X-Forwarded-Proto") == "https"
}

// toHTTPS: from outside the home network, plain http:// is moved to
// https:// whenever a certificate covers the address used, so the password
// and the session never travel in clear. A sign-in sent over http from
// outside is refused.
func toHTTPS(w http.ResponseWriter, r *http.Request) bool {
	if isHTTPS(r) || fromLocalNetwork(r) || currentConfig().TLS == "off" {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if !certs.covers(host) {
		return false
	}
	switch {
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusFound)
		return true
	case r.URL.Path == "/auth/login":
		writeJSON(w, 403, map[string]string{"error": "https_required"})
		return true
	}
	return false
}

// appLogin checks the login another Transmission app sent against
// Transmission's own, as saved in the settings. false: answered already.
func appLogin(w http.ResponseWriter, r *http.Request) bool {
	c := currentConfig()
	ip := clientIP(r)
	if c.TransmissionUser == "" && c.TransmissionPassword == "" {
		writeJSON(w, 401, map[string]string{"error": "Transmission has no login of its own here: sign in on the page instead"})
		return false
	}
	if !fails.reserve(ip) {
		writeJSON(w, 429, map[string]string{"error": "rate_limited"})
		return false
	}
	u, pw, ok := r.BasicAuth()
	if ok && hmacEqual(u, c.TransmissionUser) && hmacEqual(pw, c.TransmissionPassword) {
		fails.release(ip)
		return true
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="Transmission"`)
	writeJSON(w, 401, map[string]string{"error": "unauthenticated"})
	return false
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// clientIP: X-Real-IP is only believed from this machine (DSM's reverse
// proxy); from anyone else it could be made up to dodge the sign-in limit.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if isLoopback(r.RemoteAddr) {
		if v := r.Header.Get("X-Real-IP"); v != "" {
			return v
		}
	}
	return host
}

// fromThisNAS: a request made on the NAS itself, not passed on by a proxy.
func fromThisNAS(r *http.Request) bool {
	return isLoopback(r.RemoteAddr) && r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("X-Real-IP") == ""
}

func sessionCookie(r *http.Request) string {
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

func signedIn(r *http.Request) bool {
	return atHome(r) && !fromOtherSite(r) || validToken(currentConfig(), sessionCookie(r))
}

// fromOtherSite: a browser request made by a page of another website. At
// home no sign-in is asked, so without this any website opened on the home
// network could use Transmission and NordVPN Transmission through here.
// (A signed-in browser's cookie is SameSite=Lax: other sites' requests don't
// carry it.)
func fromOtherSite(r *http.Request) bool {
	// Opening a page (a link from DSM, a bookmark) is fine: only what a page
	// of another site does in the background, or in a frame, isn't.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return true
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

// atHome: no sign-in asked (when that's on) for a browser in the home
// network. Only a private address of its own (not this NAS itself, where a
// tunnel or a proxy could be passing someone on), and only when it uses
// the NAS by IP address or a local or certificate name: a web page from
// elsewhere that points its own name at the NAS (DNS rebinding) is not let
// in that way.
func atHome(r *http.Request) bool {
	c := currentConfig()
	if !c.HomeNoLogin || c.LoginHash == "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return false
	}
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	return homeHost(r.Host)
}

func homeHost(h string) bool {
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if h == "" {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	if !strings.Contains(h, ".") {
		return true // the NAS's own name
	}
	for _, suffix := range []string{".local", ".lan", ".home", ".home.arpa", ".internal", ".localdomain"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return certs.covers(h)
}

func setSession(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	ck := &http.Cookie{Name: cookieName, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r)}
	if maxAge != 0 {
		ck.MaxAge = maxAge
	}
	http.SetCookie(w, ck)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	w.Write(b)
}

func handle(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	// No dot segments or empty segments: the routes below go by prefix.
	if strings.Contains(p, "//") || strings.Contains("/"+p+"/", "/../") || strings.Contains("/"+p+"/", "/./") ||
		strings.Contains(r.URL.RawPath, "%2") || strings.Contains(r.URL.RawPath, "%5") {
		writeJSON(w, 400, map[string]string{"error": "bad_path"})
		return
	}
	if p == "/transmissionist/ping" {
		pingHandler(w, r)
		return
	}
	if toHTTPS(w, r) {
		return
	}
	switch {
	case inSetup() && (p == "/" || p == "" || p == "/login" || p == "/login/" || strings.HasPrefix(p, "/transmission/web")):
		if fromLocalNetwork(r) {
			http.Redirect(w, r, "/transmissionist/", http.StatusFound)
		} else {
			http.Error(w, "Transmissionist isn't set up yet: open it from your home network.", http.StatusServiceUnavailable)
		}
		return
	case p == "/login" || p == "/login/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Write(loginPage)
		return
	case p == "/transmissionist/manrope.woff2", p == "/transmissionist/manrope-greek.woff2":
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=604800")
		if p == "/transmissionist/manrope.woff2" {
			w.Write(manropeWOFF2)
		} else {
			w.Write(manropeGreekWOFF2)
		}
		return
	case p == "/transmissionist/transmissionic.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write(transmissionicSVG)
		return
	case p == "/transmissionist/icon.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Write(iconSVG)
		return
	case p == "/auth/check":
		if signedIn(r) {
			writeJSON(w, 200, nil)
		} else {
			writeJSON(w, 401, nil)
		}
		return
	case p == "/auth/logout" && r.Method == http.MethodPost:
		setSession(w, r, "", -1)
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	case p == "/auth/login" && r.Method == http.MethodPost:
		login(w, r)
		return
	case p == "/transmissionist/send":
		sendHandler(w, r)
		return
	case strings.HasPrefix(p, "/auth/passkey/"):
		passkeyLoginAPI(w, r)
		return
	case strings.HasPrefix(p, "/transmissionist/hook/"):
		hookAPI(w, r)
		return
	case strings.HasPrefix(p, "/transmissionist"):
		// Before a sign-in exists, the settings page opens from the home
		// network so one can be set; from the internet nothing does.
		setup := inSetup() && fromLocalNetwork(r)
		if !setup && !signedIn(r) && !fromDSMWindow(r) {
			if strings.HasPrefix(p, "/transmissionist/api/") {
				writeJSON(w, 401, map[string]string{"error": "unauthenticated"})
			} else {
				http.Redirect(w, r, loginURL(r), http.StatusFound)
			}
			return
		}
		settingsHandler(w, r)
		return
	}

	for _, kp := range keyPaths {
		if strings.HasPrefix(p, kp) {
			proxy(w, r, false)
			return
		}
	}
	if r.Header.Get("Authorization") != "" && !signedIn(r) {
		// Another Transmission app with Transmission's own login. Checked
		// here, against the login saved in the settings: with any header
		// let through, anyone could reach a Transmission that has no login
		// of its own, or guess its password with no limit.
		if !appLogin(w, r) {
			return
		}
		proxy(w, r, false)
		return
	}
	// What a phone fetches without the session when adding the app to its
	// Home Screen (the app's description, its icons and launch screens):
	// served to everyone, so the app installs as a full-screen app. Nothing
	// in them is private.
	if publicWebUIFile(p) && serveWebUI(w, r) {
		return
	}
	if signedIn(r) {
		switch {
		case p == "/" || p == "":
			http.Redirect(w, r, "/transmission/web/", http.StatusFound)
			return
		case p == "/vpn/webui" || p == "/vpn/webui/update":
			if webuiServed() {
				webuiAPI(w, r)
				return
			}
		case strings.HasPrefix(p, "/transmission/web"):
			if serveWebUI(w, r) {
				return
			}
		}
		proxy(w, r, true)
		return
	}
	if r.Method == http.MethodGet && (p == "/" || p == "" || strings.HasPrefix(p, "/transmission")) {
		http.Redirect(w, r, loginURL(r), http.StatusFound)
		return
	}
	writeJSON(w, 401, map[string]string{"error": "unauthenticated"})
}

func login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !fails.reserve(ip) {
		writeJSON(w, 429, map[string]string{"error": "rate_limited"})
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	c := currentConfig()
	// The password is checked even for a wrong name, so the time taken
	// doesn't tell names apart.
	pwOK := c.LoginHash != "" && checkPasswordLimited(c.LoginHash, in.Password)
	ok := c.LoginUser != "" && hmacEqual(in.Username, c.LoginUser) && pwOK
	if !ok {
		// The try was counted before checking (so parallel guesses count too).
		time.Sleep(400 * time.Millisecond)
		log.Printf("sign-in refused for %q from %s", trimForLog(in.Username), ip)
		writeJSON(w, 401, map[string]string{"error": "invalid_credentials"})
		return
	}
	fails.clear(ip)
	ttl := time.Duration(c.SessionHours) * time.Hour
	maxAge := 0
	if in.Remember {
		ttl = time.Duration(c.RememberDays) * 24 * time.Hour
		maxAge = int(ttl.Seconds())
	}
	setSession(w, r, makeToken(c, ttl), maxAge)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func hmacEqual(a, b string) bool {
	return hmac.Equal([]byte(mac("cmp", a)), []byte(mac("cmp", b)))
}

func trimForLog(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// ---- Passing requests on ----------------------------------------------------

var backendTransport = &http.Transport{
	Proxy:                 nil,
	MaxIdleConnsPerHost:   16,
	IdleConnTimeout:       90 * time.Second,
	ResponseHeaderTimeout: 60 * time.Second,
}

const maxBody = 64 << 20 // a .torrent sent through RPC is a few MB at most

func proxy(w http.ResponseWriter, r *http.Request, injectAuth bool) {
	c := currentConfig()
	backend := c.TransmissionURL
	if strings.HasPrefix(r.URL.Path, "/vpn/") {
		backend = vpnURL(c)
	}
	target, err := url.Parse(backend)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "backend_address"})
		return
	}
	if r.ContentLength > maxBody {
		writeJSON(w, 413, map[string]string{"error": "too_large"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	origin := target.Scheme + "://" + target.Host
	rp := &httputil.ReverseProxy{
		Transport: backendTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			pr.Out.Header.Del("Cookie")
			// Headers the helpers on this NAS trust from 127.0.0.1 (DSM's
			// settings window sends X-Dsm-*): never from a visitor.
			for k := range pr.Out.Header {
				lk := strings.ToLower(k)
				if strings.HasPrefix(lk, "x-dsm-") || strings.HasPrefix(lk, "x-forwarded-") || lk == "x-real-ip" || lk == "forwarded" {
					pr.Out.Header.Del(k)
				}
			}
			if isHTTPS(r) {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			}
			if injectAuth {
				pr.Out.Header.Del("Authorization")
				if c.TransmissionUser != "" || c.TransmissionPassword != "" {
					pr.Out.SetBasicAuth(c.TransmissionUser, c.TransmissionPassword)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// Transmission's redirects name its own address: send the browser
			// the path instead, so it comes back through here.
			if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, origin) {
				rest := "/" + strings.TrimLeft(strings.TrimPrefix(loc, origin), "/")
				resp.Header.Set("Location", rest)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSON(w, 502, map[string]string{"error": "backend_unreachable"})
		},
	}
	rp.ServeHTTP(w, r)
}

// vpnURL: NordVPN Transmission's helper. On its usual address, the port it
// was given in its own settings is followed (it writes it for DSM's window).
var nordvpnPortFile = "/var/packages/NordVPNTransmission/target/ui/port"

func vpnURL(c Config) string {
	if c.VPNURL != "http://127.0.0.1:9095" {
		return c.VPNURL // set by hand
	}
	b, err := os.ReadFile(nordvpnPortFile)
	if err != nil {
		return c.VPNURL
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 || n > 65535 {
		return c.VPNURL
	}
	return fmt.Sprintf("http://127.0.0.1:%d", n)
}

func publicWebUIFile(p string) bool {
	if strings.Contains(p, "..") {
		return false
	}
	switch {
	case p == "/transmission/web/manifest.json":
		return true
	case strings.HasPrefix(p, "/transmission/web/assets/icon/"), strings.HasPrefix(p, "/transmission/web/assets/splash/"):
		return strings.HasSuffix(p, ".png") || strings.HasSuffix(p, ".svg")
	}
	return false
}
