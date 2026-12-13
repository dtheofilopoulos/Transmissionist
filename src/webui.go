package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The Transmissionic web UI, served from the package's own copy in
// var/webui/current. Transmission's updates put back Transmission's default
// web UI in its own folder; this copy isn't touched by them, so the page
// people open through the sign-in stays Transmissionic. Kept up to date from
// GitHub's releases.

var webuiReleases = envOr("TRANSMISSIONIST_WEBUI_RELEASES", "https://github.com/dtheofilopoulos/Transmissionic/releases")

func webuiDir() string { return filepath.Join(varDir, "webui", "current") }

var tagRe = regexp.MustCompile(`^v?\d+(\.\d+){1,3}([-.][0-9A-Za-z.]+)?$`)

// Files that belong to the NAS rather than to a release: the NAS helper
// writes vpn.json into Transmission's web folder, and default.json is kept
// there across updates. Asked from Transmission first. (updater.json there
// describes that folder's copy, not this one: not passed on.)
var nasFiles = map[string]bool{"vpn.json": true, "default.json": true}

func webuiServed() bool {
	if !currentConfig().WebUI {
		return false
	}
	_, err := os.Stat(filepath.Join(webuiDir(), "index.html"))
	return err == nil
}

func installedWebUI() string {
	b, err := os.ReadFile(filepath.Join(webuiDir(), "version.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func installedBuild() string {
	b, err := os.ReadFile(filepath.Join(webuiDir(), "build.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

var hashedAsset = regexp.MustCompile(`^(js|css|fonts|img)/[^/]+\.[A-Za-z0-9_-]{8,}\.[a-z0-9]+$`)

// serveWebUI answers /transmission/web/... from the local copy. false: not
// served here (no copy, or a NAS file Transmission has), so the request goes
// on to Transmission.
func serveWebUI(w http.ResponseWriter, r *http.Request) bool {
	if !webuiServed() || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	p := r.URL.Path
	if p == "/transmission/web" {
		http.Redirect(w, r, "/transmission/web/", http.StatusFound)
		return true
	}
	rel := strings.TrimPrefix(p, "/transmission/web/")
	if rel == p {
		return false
	}
	rel = path.Clean("/" + rel)[1:]
	if rel == "" {
		rel = "index.html"
	}
	if nasFiles[rel] && serveFromTransmission(w, r, "/transmission/web/"+rel) {
		return true
	}
	full := filepath.Join(webuiDir(), filepath.FromSlash(rel))
	f, err := os.Open(full)
	if err != nil {
		if nasFiles[rel] || rel == "updater.json" {
			writeJSON(w, 404, map[string]string{"error": "not_found"})
			return true
		}
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	if ct := mime.TypeByExtension(filepath.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	switch {
	case hashedAsset.MatchString(rel):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, rel, st.ModTime(), f)
	return true
}

// serveFromTransmission answers with Transmission's own copy of a NAS file
// when it has one. (Transmission's web server answers only GET: a HEAD gets
// "501 Not Implemented", so asking first with HEAD always missed them.)
func serveFromTransmission(w http.ResponseWriter, r *http.Request, p string) bool {
	c := currentConfig()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, c.TransmissionURL+p, nil)
	if err != nil {
		return false
	}
	if c.TransmissionUser != "" || c.TransmissionPassword != "" {
		req.SetBasicAuth(c.TransmissionUser, c.TransmissionPassword)
	}
	cl := &http.Client{Transport: backendTransport, Timeout: 5 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return false
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method != http.MethodHead {
		w.Write(b)
	}
	return true
}

// ---- Updates ------------------------------------------------------------------

type WebUIState struct {
	Running   bool      `json:"running"`
	Step      string    `json:"step,omitempty"`
	Installed string    `json:"installed,omitempty"`
	Latest    string    `json:"latest,omitempty"`
	Error     string    `json:"error,omitempty"`
	Done      time.Time `json:"done,omitzero"`
}

type webuiUpdater struct {
	mu sync.Mutex
	st WebUIState
}

var webui = &webuiUpdater{}

func (u *webuiUpdater) state() WebUIState {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.st
	s.Installed = installedWebUI()
	return s
}

func (u *webuiUpdater) step(s string) {
	u.mu.Lock()
	u.st.Step = s
	u.mu.Unlock()
}

// webuiAPI answers the web UI's own "Update now" (it asks /vpn/webui): when
// the page is served from this copy, this copy is what gets updated.
func webuiAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/vpn/webui/update" {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "method"})
			return
		}
		if !sameOrigin(r) { // a JSON body: another website can't send it
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		if err := webui.start(true); err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 202, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, 200, webui.state())
}

func (u *webuiUpdater) start(force bool) error {
	u.mu.Lock()
	if u.st.Running {
		u.mu.Unlock()
		return errors.New("an update is already running")
	}
	u.st = WebUIState{Running: true, Step: "checking"}
	u.mu.Unlock()
	go func() {
		tag, changed, err := u.install(force)
		u.mu.Lock()
		u.st.Running, u.st.Step, u.st.Done, u.st.Latest = false, "", time.Now(), tag
		if err != nil {
			u.st.Error = err.Error()
		}
		u.mu.Unlock()
		switch {
		case err != nil:
			log.Printf("web UI update: %v", err)
		case changed:
			log.Printf("web UI %s installed", tag)
		}
	}()
	return nil
}

var httpClient = &http.Client{Timeout: 5 * time.Minute}

// latestTag reads the tag the "latest release" page redirects to.
func latestTag() (string, error) {
	c := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(webuiReleases + "/latest")
	if err != nil {
		return "", fmt.Errorf("couldn't reach GitHub: %v", err)
	}
	resp.Body.Close()
	tag := path.Base(resp.Header.Get("Location"))
	if !tagRe.MatchString(tag) {
		return "", errors.New("couldn't read the latest release from GitHub")
	}
	return tag, nil
}

func fetch(url string, limit int64) ([]byte, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("too large")
	}
	return b, nil
}

// install puts the latest release in place, unless it is already there
// (same version and build). changed: something new was installed.
func (u *webuiUpdater) install(force bool) (tag string, changed bool, err error) {
	tag, err = latestTag()
	if err != nil {
		return "", false, err
	}
	build := ""
	if b, err := fetch(fmt.Sprintf("%s/download/%s/build.txt", webuiReleases, tag), 4096); err == nil {
		build = strings.TrimSpace(string(b))
	}
	if !force && installedWebUI() == tag && (build == "" || build == installedBuild()) {
		return tag, false, nil
	}
	u.step("downloading")
	pkg, err := fetch(fmt.Sprintf("%s/download/%s/Transmissionic-webui-%s.tar.gz", webuiReleases, tag, tag), 100<<20)
	if err != nil {
		return tag, false, fmt.Errorf("download failed: %v", err)
	}
	u.step("unpacking")
	if err := installWebUI(pkg); err != nil {
		return tag, false, err
	}
	return tag, true, nil
}

// installWebUI unpacks a release next to the current copy and swaps the
// folders, so the page is never half-installed.
func installWebUI(tgz []byte) error {
	base := filepath.Join(varDir, "webui")
	if err := os.MkdirAll(base, 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(base, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := untar(tgz, tmp); err != nil {
		return fmt.Errorf("unpacking failed: %v", err)
	}
	idx, err := os.ReadFile(filepath.Join(tmp, "index.html"))
	if err != nil || !bytes.Contains(bytes.ToLower(idx), []byte("transmissionic")) {
		return errors.New("the download isn't a Transmissionic web UI")
	}
	cur := webuiDir()
	old := filepath.Join(base, ".old")
	os.RemoveAll(old)
	if _, err := os.Stat(cur); err == nil {
		if err := os.Rename(cur, old); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, cur); err != nil {
		os.Rename(old, cur)
		return err
	}
	os.RemoveAll(old)
	return nil
}

func untar(tgz []byte, dst string) error {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean("/" + h.Name)[1:]
		if name == "" {
			continue
		}
		out := filepath.Join(dst, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(out, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > 200<<20 {
				return errors.New("too large")
			}
			if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, h.Size)); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		default:
			// links and anything else: not part of a web UI
		}
	}
}

// keepWebUI installs the web UI when there is none, then checks for a new
// release every 6 hours (when automatic updates are on).
func keepWebUI(stop <-chan struct{}) {
	first := true
	for {
		c := currentConfig()
		if c.WebUI && (first || c.WebUIAuto) {
			if _, err := os.Stat(filepath.Join(webuiDir(), "index.html")); err != nil || c.WebUIAuto {
				webui.start(false)
			}
		}
		first = false
		wait := 6 * time.Hour
		if !webuiServed() {
			wait = 30 * time.Minute // none yet (GitHub unreachable): sooner
		}
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
	}
}
