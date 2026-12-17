package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Live updates: instead of every open Transmissionic asking Transmission for
// the list every few seconds, Transmissionist asks once and sends each one
// only the torrents that changed, as they change (server-sent events). The
// answer has the shape of Transmission's own "recently active" answer
// ({"torrents": [...], "removed": [...]}), so the app merges it the way it
// already merges its own refreshes. Several devices with the same fields
// share one feed.

type liveFeed struct {
	fields []string
	subs   map[*liveSub]struct{}
	snap   map[float64]string    // id → the row as last sent
	gone   map[float64]time.Time // removed ones already told (Transmission repeats them for a minute)
	stop   chan struct{}
}

type liveSub struct {
	ch    chan []byte
	every time.Duration
	lost  bool // a batch didn't fit: the device should fetch the whole list
}

var live struct {
	sync.Mutex
	feeds map[string]*liveFeed
}

var liveFieldRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,40}$`)

// liveFields: the fields asked for, checked (letters only, "id" always in).
func liveFields(q string) ([]string, bool) {
	seen := map[string]bool{"id": true}
	out := []string{"id"}
	for _, f := range strings.Split(q, ",") {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		if !liveFieldRe.MatchString(f) || len(out) >= 64 {
			return nil, false
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Strings(out[1:])
	return out, len(out) > 1
}

func liveHandler(w http.ResponseWriter, r *http.Request) {
	fields, ok := liveFields(r.URL.Query().Get("fields"))
	if !ok {
		writeJSON(w, 400, map[string]string{"error": "fields"})
		return
	}
	every := 2 * time.Second
	if n, err := strconv.Atoi(r.URL.Query().Get("every")); err == nil {
		every = time.Duration(min(max(n, 1), 60)) * time.Second
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, nil)
		return
	}
	// The stream stays open: no write deadline for it (the server's 10
	// minutes are for ordinary answers). It's closed after 30 minutes
	// anyway, and the app opens it again.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fmt.Fprintf(w, "retry: 3000\n\n")
	fl.Flush()

	sub := &liveSub{ch: make(chan []byte, 32), every: every}
	key := strings.Join(fields, ",")
	live.Lock()
	if live.feeds == nil {
		live.feeds = map[string]*liveFeed{}
	}
	f := live.feeds[key]
	if f == nil {
		if len(live.feeds) >= 8 {
			live.Unlock()
			fmt.Fprintf(w, "event: busy\ndata: {}\n\n")
			fl.Flush()
			return
		}
		f = &liveFeed{fields: fields, subs: map[*liveSub]struct{}{}, snap: map[float64]string{}, gone: map[float64]time.Time{}, stop: make(chan struct{})}
		live.feeds[key] = f
		go f.run(key)
	}
	f.subs[sub] = struct{}{}
	live.Unlock()
	defer func() {
		live.Lock()
		delete(f.subs, sub)
		if len(f.subs) == 0 && live.feeds[key] == f {
			delete(live.feeds, key)
			close(f.stop)
		}
		live.Unlock()
	}()

	end := time.NewTimer(30 * time.Minute)
	defer end.Stop()
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	var pending []byte // changes waiting for this device's turn
	turn := time.NewTicker(every)
	defer turn.Stop()
	lastSent := time.Now()
	send := func(b []byte) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		lastSent = time.Now()
		return true
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-end.C:
			return
		case b := <-sub.ch:
			if bytes.HasPrefix(b, []byte("event:")) {
				if _, err := fmt.Fprintf(w, "%s\n\n", b); err != nil {
					return
				}
				fl.Flush()
				continue
			}
			pending = mergeChanges(pending, b)
		case <-turn.C:
			live.Lock()
			lost := sub.lost
			sub.lost = false
			live.Unlock()
			if lost {
				pending = nil
				if _, err := fmt.Fprintf(w, "event: resync\ndata: {}\n\n"); err != nil {
					return
				}
				fl.Flush()
				continue
			}
			if pending != nil {
				if !send(pending) {
					return
				}
				pending = nil
			} else if time.Since(lastSent) > 25*time.Second {
				// Nothing changed: still a word now and then, so the app
				// refreshes what depends on the time ("Active" and so on).
				if !send([]byte(`{"torrents":[],"removed":[]}`)) {
					return
				}
			}
		case <-beat.C:
			if _, err := fmt.Fprintf(w, ": still here\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

type liveChanges struct {
	Torrents []json.RawMessage `json:"torrents"`
	Removed  []float64         `json:"removed"`
}

// mergeChanges: two batches as one (a torrent's newest row wins).
func mergeChanges(a, b []byte) []byte {
	if a == nil {
		return b
	}
	var x, y liveChanges
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return b
	}
	idOf := func(raw json.RawMessage) float64 {
		var v struct {
			ID float64 `json:"id"`
		}
		_ = json.Unmarshal(raw, &v)
		return v.ID
	}
	rows := map[float64]json.RawMessage{}
	var order []float64
	for _, t := range append(x.Torrents, y.Torrents...) {
		id := idOf(t)
		if _, ok := rows[id]; !ok {
			order = append(order, id)
		}
		rows[id] = t
	}
	gone := map[float64]bool{}
	for _, id := range append(x.Removed, y.Removed...) {
		gone[id] = true
	}
	out := liveChanges{Torrents: []json.RawMessage{}, Removed: []float64{}}
	for _, id := range order {
		if !gone[id] {
			out.Torrents = append(out.Torrents, rows[id])
		}
	}
	for id := range gone {
		out.Removed = append(out.Removed, id)
	}
	b2, _ := json.Marshal(out)
	return b2
}

// run asks Transmission for what changed, as often as the quickest device
// wants it, and hands each device the torrents whose rows changed.
func (f *liveFeed) run(key string) {
	failing := false
	for {
		live.Lock()
		every := 60 * time.Second
		for s := range f.subs {
			every = min(every, s.every)
		}
		live.Unlock()
		select {
		case <-f.stop:
			return
		case <-time.After(every):
		}
		raw, err := trCall("torrent-get", map[string]any{"ids": "recently-active", "fields": f.fields})
		if err != nil {
			if !failing {
				failing = true
				b, _ := json.Marshal(map[string]string{"error": err.Error()})
				f.broadcast(append([]byte("event: trouble\ndata: "), b...))
			}
			continue
		}
		if failing {
			failing = false
			f.broadcast([]byte("event: back\ndata: {}"))
		}
		var got liveChanges
		if json.Unmarshal(raw, &got) != nil {
			continue
		}
		out := liveChanges{Torrents: []json.RawMessage{}, Removed: []float64{}}
		for _, t := range got.Torrents {
			var v struct {
				ID float64 `json:"id"`
			}
			if json.Unmarshal(t, &v) != nil {
				continue
			}
			if f.snap[v.ID] != string(t) {
				f.snap[v.ID] = string(t)
				out.Torrents = append(out.Torrents, t)
			}
		}
		now := time.Now()
		for id, at := range f.gone {
			if now.Sub(at) > 3*time.Minute {
				delete(f.gone, id)
			}
		}
		for _, id := range got.Removed {
			if _, told := f.gone[id]; told {
				continue
			}
			f.gone[id] = now
			delete(f.snap, id)
			out.Removed = append(out.Removed, id)
		}
		if len(out.Torrents) == 0 && len(out.Removed) == 0 {
			continue
		}
		b, _ := json.Marshal(out)
		f.broadcast(b)
	}
}

func (f *liveFeed) broadcast(b []byte) {
	live.Lock()
	defer live.Unlock()
	for s := range f.subs {
		select {
		case s.ch <- b:
		default: // a device that can't keep up fetches the whole list instead
			s.lost = true
		}
	}
}
