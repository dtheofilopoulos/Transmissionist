package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Send to NAS: an iPhone Shortcut in the share sheet (or any script) adds a
// magnet link, a .torrent file or a link to one, with a key of its own
// instead of the sign-in. The key is made in the settings and can be
// replaced or turned off there; it can only add torrents.
//
//	POST /transmissionist/send
//	Authorization: Bearer <key>
//	{"link": "magnet:?…" | "https://…/x.torrent"}  or  {"torrent": "<base64>"}
//	or the plain text itself (a page shared from Safari: the first magnet
//	link in it is used).

var magnetRe = regexp.MustCompile(`magnet:\?[^\s"'<>]+`)

func newSendKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func sendHandler(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "POST only"})
		return
	}
	if !isHTTPS(r) && !fromLocalNetwork(r) {
		writeJSON(w, 403, map[string]string{"error": "https_required"})
		return
	}
	c := currentConfig()
	if c.SendKey == "" {
		writeJSON(w, 404, map[string]string{"error": "Send to NAS is off: make a key in Transmissionist's settings."})
		return
	}
	if !fails.reserve(ip) {
		writeJSON(w, 429, map[string]string{"error": "rate_limited"})
		return
	}
	key := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if key == "" {
		key = r.Header.Get("X-Send-Key")
	}
	if subtle.ConstantTimeCompare([]byte(key), []byte(c.SendKey)) != 1 {
		time.Sleep(400 * time.Millisecond)
		log.Printf("Send to NAS refused from %s: wrong key", ip)
		writeJSON(w, 401, map[string]string{"error": "wrong key"})
		return
	}
	fails.clear(ip)
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "couldn't read it"})
		return
	}
	args := map[string]any{}
	var in struct {
		Link    string `json:"link"`
		Torrent string `json:"torrent"`
		Paused  bool   `json:"paused"`
	}
	text := string(body)
	if json.Unmarshal(body, &in) == nil && (in.Link != "" || in.Torrent != "") {
		text = in.Link
	}
	switch {
	case in.Torrent != "":
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Torrent))
		if err != nil || len(b) == 0 || b[0] != 'd' {
			writeJSON(w, 400, map[string]string{"error": "that isn't a .torrent file"})
			return
		}
		args["metainfo"] = base64.StdEncoding.EncodeToString(b)
	case isTorrentFile(body):
		args["metainfo"] = base64.StdEncoding.EncodeToString(body) // the file itself
	default:
		if m := magnetRe.FindString(text); m != "" {
			args["filename"] = m
		} else if t := strings.TrimSpace(text); (strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://")) && !strings.ContainsAny(t, " \n\t") && len(t) < 4096 {
			// A link: a .torrent file, or a page with a magnet link on it
			// (a page shared from Safari).
			b, err := fetchLink(t)
			switch {
			case err != nil:
				writeJSON(w, 502, map[string]string{"error": "couldn't open the link: " + err.Error()})
				return
			case isTorrentFile(b):
				args["metainfo"] = base64.StdEncoding.EncodeToString(b)
			case magnetRe.Match(b):
				args["filename"] = html.UnescapeString(string(magnetRe.Find(b)))
			default:
				writeJSON(w, 400, map[string]string{"error": "no magnet link or .torrent file at that link"})
				return
			}
		} else {
			writeJSON(w, 400, map[string]string{"error": "no magnet link, .torrent file or link to one in what was sent"})
			return
		}
	}
	if in.Paused {
		args["paused"] = true
	}
	raw, err := trCall("torrent-add", args)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	var out struct {
		Added *struct {
			Name string `json:"name"`
		} `json:"torrent-added"`
		Dup *struct {
			Name string `json:"name"`
		} `json:"torrent-duplicate"`
	}
	_ = json.Unmarshal(raw, &out)
	switch {
	case out.Added != nil:
		log.Printf("Send to NAS: added %q (from %s)", trimForLog(out.Added.Name), ip)
		writeJSON(w, 200, map[string]any{"ok": true, "name": out.Added.Name, "message": "Added: " + out.Added.Name})
	case out.Dup != nil:
		writeJSON(w, 200, map[string]any{"ok": true, "duplicate": true, "name": out.Dup.Name, "message": "Already there: " + out.Dup.Name})
	default:
		writeJSON(w, 200, map[string]any{"ok": true, "message": "Sent to Transmission."})
	}
}

// isTorrentFile: bencoded, with an info dictionary near the start.
func isTorrentFile(b []byte) bool {
	return len(b) > 10 && b[0] == 'd' && bytes.Contains(b[:min(len(b), 1<<16)], []byte("4:info"))
}

// fetchLink: what a shared link points at (4 MB at most).
func fetchLink(u string) ([]byte, error) {
	cl := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Transmissionist)")
	resp, err := cl.Do(req)
	if err != nil {
		return nil, errors.New("it didn't answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}
