package main

// Notifications on phones and computers (Web Push, push.go): downloads that
// finished, read from Transmission itself; and the messages NordVPN
// Transmission hands over (VPN lost and back, RSS, cleanup), so every device
// notification comes from here.

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// --- the key NordVPN Transmission's helper uses to hand messages over ----------

func notifyKeyPath() string { return filepath.Join(varDir, "notify.key") }

var notifyKeyVal struct {
	sync.Mutex
	v string
}

// writeNotifyKey: a key only this package (and root) can read. The helper of
// NordVPN Transmission runs as root, reads it, and sends it with each message.
func writeNotifyKey() {
	k := ""
	if b, err := os.ReadFile(notifyKeyPath()); err == nil {
		k = strings.TrimSpace(string(b))
	}
	if len(k) < 32 {
		k = randomHex(24)
		if err := writeFileAtomic(notifyKeyPath(), []byte(k+"\n"), 0600); err != nil {
			log.Printf("notifications key: %v", err)
			return
		}
	}
	notifyKeyVal.Lock()
	notifyKeyVal.v = k
	notifyKeyVal.Unlock()
}

func fromNordVPNHelper(r *http.Request) bool {
	if !isLoopback(r.RemoteAddr) || !fromThisNAS(r) || r.Header.Get("Forwarded") != "" {
		return false
	}
	notifyKeyVal.Lock()
	key := notifyKeyVal.v
	notifyKeyVal.Unlock()
	k := r.Header.Get("X-Tm-Key")
	return key != "" && k != "" && subtle.ConstantTimeCompare([]byte(k), []byte(key)) == 1
}

// notifyHook: /transmissionist/hook/notify and /hook/push-import.
func notifyHook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, nil)
		return
	}
	if !fromNordVPNHelper(r) {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		writeJSON(w, 400, nil)
		return
	}
	lastHandOver.Lock()
	lastHandOver.at = time.Now()
	lastHandOver.Unlock()
	switch r.URL.Path {
	case "/transmissionist/hook/hello":
		writeJSON(w, 200, map[string]any{"ok": true, "devices": push.Count()})
	case "/transmissionist/hook/notify":
		var in struct {
			PushMsg
			Urgent bool `json:"urgent"`
		}
		if json.Unmarshal(body, &in) != nil || strings.TrimSpace(in.Title) == "" {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		in.Title, in.Body, in.Tag, in.URL = trimLine(in.Title, 120), trimLine(in.Body, 1000), trimLine(in.Tag, 64), ""
		devices := push.Count()
		// Answered at once; sending to every device can take a while. One
		// queue, so "VPN back on" never overtakes "VPN connection lost".
		select {
		case handedOver <- queued{in.PushMsg, in.Urgent}:
		default:
			writeJSON(w, 503, map[string]string{"error": "too many notifications waiting"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "devices": devices})
	case "/transmissionist/hook/push-import":
		var in struct {
			D    string    `json:"d"`
			Subs []PushSub `json:"subs"`
		}
		if json.Unmarshal(body, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		d, err := b64any(in.D)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad key"})
			return
		}
		took, err := push.Adopt(d, in.Subs)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if took {
			log.Printf("notifications: took over %d device(s) from NordVPN Transmission", push.Count())
		}
		writeJSON(w, 200, map[string]any{"ok": true, "took": took, "devices": push.Count()})
	default:
		writeJSON(w, 404, nil)
	}
}

type queued struct {
	m      PushMsg
	urgent bool
}

var handedOver = make(chan queued, 64)

// sendHandedOver sends NordVPN Transmission's messages, in order.
func sendHandedOver(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case q := <-handedOver:
			if err := push.Send(q.m, q.urgent); err != nil {
				log.Printf("notification not sent: %v", err)
			}
		}
	}
}

var lastHandOver struct {
	sync.Mutex
	at time.Time
}

// nordvpnHandsOver: has NordVPN Transmission's helper sent anything lately?
func nordvpnHandsOver() bool {
	lastHandOver.Lock()
	defer lastHandOver.Unlock()
	return !lastHandOver.at.IsZero() && time.Since(lastHandOver.at) < 2*time.Hour
}

// --- the API Transmissionic uses (/transmissionist/api/push…) -------------------

func pushAPI(w http.ResponseWriter, r *http.Request, p string, body []byte) {
	var in PushSub
	if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &in) != nil {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	switch p {
	case "/transmissionist/api/push":
		k, err := push.PublicKey()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"key": k, "subscribed": in.Endpoint != "" && push.Has(in.Endpoint), "devices": push.Count(), "from": "Transmissionist", "webui": webuiServed()})
	case "/transmissionist/api/push/subscribe":
		if err := push.Add(in); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("notifications: on for a device (%s)", firstOf(in.Name, pushHost(in.Endpoint)))
		writeJSON(w, 200, map[string]any{"ok": true, "devices": push.Count()})
	case "/transmissionist/api/push/unsubscribe":
		push.Remove(in.Endpoint)
		writeJSON(w, 200, map[string]any{"ok": true, "devices": push.Count()})
	case "/transmissionist/api/push/test":
		msg := PushMsg{Title: "Transmissionist", Body: "Notifications are on for this device.", Tag: "test"}
		var err error
		if in.Endpoint != "" {
			err = push.SendTo(in.Endpoint, msg)
		} else if push.Count() == 0 {
			err = errors.New("no device has notifications on yet: turn them on in Transmissionic → Settings → This device")
		} else {
			msg.Body = "Notifications are on. This is how finished downloads will show."
			err = push.Send(msg, false)
		}
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case "/transmissionist/api/push/settings":
		var s struct {
			Downloads bool `json:"downloads"`
		}
		if json.Unmarshal(body, &s) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_request"})
			return
		}
		if _, err := updateConfig(func(c *Config) error { c.PushDownloads = s.Downloads; return nil }); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeJSON(w, 404, map[string]string{"error": "not_found"})
	}
}

// --- finished downloads ----------------------------------------------------------

type doneWatch struct {
	mu         sync.Mutex
	since      int64            // the last look (Unix seconds); 0 before the first
	reported   map[string]int64 // hash -> the finish time already reported
	incomplete map[string]bool  // unfinished at the last look
	lastErr    string
}

var done = &doneWatch{}

type rpcTorrent struct {
	Hash  string `json:"hashString"`
	Name  string `json:"name"`
	Left  int64  `json:"leftUntilDone"`
	Size  int64  `json:"sizeWhenDone"`
	Error int    `json:"error"`
	Done  int64  `json:"doneDate"` // when it finished (Unix seconds), 0 if not
}

// torrents asks Transmission for every torrent (only the few fields needed).
func transmissionTorrents() ([]rpcTorrent, error) {
	raw, err := trCall("torrent-get", map[string]any{"fields": []string{"hashString", "name", "leftUntilDone", "sizeWhenDone", "error", "doneDate"}})
	if err != nil {
		return nil, err
	}
	var out struct {
		Torrents []rpcTorrent `json:"torrents"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Torrents, nil
}

// trCall: one call to Transmission's RPC with the saved login; its
// "arguments" back.
func trCall(method string, args any) (json.RawMessage, error) {
	c := currentConfig()
	q, err := json.Marshal(map[string]any{"method": method, "arguments": args})
	if err != nil {
		return nil, err
	}
	cl := &http.Client{Transport: backendTransport, Timeout: 30 * time.Second}
	call := func(sid string) (*http.Response, []byte, error) {
		req, err := http.NewRequest("POST", strings.TrimRight(c.TransmissionURL, "/")+"/transmission/rpc", bytes.NewReader(q))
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
		resp, err := cl.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		return resp, b, err
	}
	resp, b, err := call(rpcSession.get())
	if err == nil && resp.StatusCode == 409 {
		sid := resp.Header.Get("X-Transmission-Session-Id")
		rpcSession.set(sid)
		resp, b, err = call(sid)
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Transmission answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Result    string          `json:"result"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Result != "success" {
		return nil, errors.New("Transmission: " + out.Result)
	}
	return out.Arguments, nil
}

// Transmission's session id, kept between calls (it answers 409 with a new one).
type sessionID struct {
	sync.Mutex
	v string
}

func (s *sessionID) get() string  { s.Lock(); defer s.Unlock(); return s.v }
func (s *sessionID) set(v string) { s.Lock(); s.v = v; s.Unlock() }

var rpcSession = &sessionID{}

// check reports torrents that finished since the last look, by the time
// Transmission says they finished: a check of files already there doesn't
// count, and one added and finished between two looks does. The first look
// only learns what's there.
func (d *doneWatch) check(ts []rpcTorrent, now int64) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	first := d.since == 0
	seen := make(map[string]int64, len(ts))
	open := map[string]bool{}
	var finished []string
	for _, t := range ts {
		if t.Hash == "" {
			continue
		}
		if t.Left != 0 || t.Size <= 0 {
			open[t.Hash] = true
			continue
		}
		if t.Done <= 0 {
			continue // complete without downloading here (files already there)
		}
		seen[t.Hash] = t.Done
		// By its finish time, or (should Transmission's clock differ) because
		// it was still downloading at the last look.
		if !first && (t.Done >= d.since-60 || d.incomplete[t.Hash]) && d.reported[t.Hash] != t.Done {
			finished = append(finished, t.Name)
		}
	}
	d.reported, d.incomplete, d.since = seen, open, now
	return finished
}

// watchDownloads looks every 30 seconds while a device has notifications on.
func watchDownloads(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(30 * time.Second):
		}
		if push.Count() == 0 || !currentConfig().PushDownloads {
			done.mu.Lock()
			done.since = 0 // start afresh when turned on again
			done.mu.Unlock()
			continue
		}
		ts, err := transmissionTorrents()
		if err != nil {
			done.mu.Lock()
			if e := err.Error(); e != done.lastErr {
				done.lastErr = e
				log.Printf("finished downloads: can't ask Transmission: %v", err)
			}
			done.mu.Unlock()
			continue
		}
		done.mu.Lock()
		done.lastErr = ""
		done.mu.Unlock()
		names := done.check(ts, time.Now().Unix())
		if len(names) > 3 {
			names = []string{fmt.Sprintf("%d downloads finished", len(names))}
		}
		for _, n := range names {
			if err := push.Send(PushMsg{Title: "Download finished", Body: n, Tag: "download-" + trimLine(n, 40)}, false); err != nil {
				log.Printf("notification not sent: %v", err)
			}
		}
	}
}
