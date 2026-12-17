package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What a torrent is: Radarr and Sonarr know which movie or episode each of
// their downloads is (by the torrent's hash, their "download id"), so the
// web UI can show a poster and "The Simpsons · S38E11" instead of the file
// name. Posters are fetched from Radarr/Sonarr and kept here a week. Jellyfin
// running on this NAS gives the finished ones a "Watch" link.

type mediaInfo struct {
	Kind    string `json:"kind"` // "movie" or "episode"
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	Season  int    `json:"season,omitempty"`
	Episode int    `json:"episode,omitempty"`
	EpTitle string `json:"episodeTitle,omitempty"`
	Poster  string `json:"poster,omitempty"` // a path on this server
}

type mediaRef struct {
	app     string // radarr or sonarr
	id      int    // movie or series
	episode int
}

var media struct {
	sync.Mutex
	index    map[string]mediaRef // HASH → what it is
	indexAt  time.Time
	missed   map[string]time.Time // hashes asked about one by one, not found
	found    map[string]mediaRef  // hashes asked about one by one, found
	movies   map[int]mediaInfo
	series   map[int]mediaInfo
	episodes map[int][3]any // season, episode, title
	jfAt     time.Time
	jfPort   int
}

var hashRe = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// arrGet: like arrDo, with room for long answers (history pages).
func arrGet(conn ArrConn, path string, out any) error {
	if conn.URL == "" || conn.Key == "" {
		return errors.New("not set up")
	}
	req, err := http.NewRequest("GET", strings.TrimRight(conn.URL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", conn.Key)
	cl := &http.Client{Timeout: 20 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

type arrHistory struct {
	Records []struct {
		DownloadID string `json:"downloadId"`
		MovieID    int    `json:"movieId"`
		SeriesID   int    `json:"seriesId"`
		EpisodeID  int    `json:"episodeId"`
	} `json:"records"`
}

func (h arrHistory) add(app string, idx map[string]mediaRef) {
	for _, r := range h.Records {
		d := strings.ToUpper(r.DownloadID)
		if !hashRe.MatchString(d) {
			continue
		}
		if _, ok := idx[d]; ok {
			continue // the newest grab wins (history comes newest first)
		}
		if app == "radarr" && r.MovieID > 0 {
			idx[d] = mediaRef{app, r.MovieID, 0}
		} else if app == "sonarr" && r.SeriesID > 0 {
			idx[d] = mediaRef{app, r.SeriesID, r.EpisodeID}
		}
	}
}

// refreshIndex: the last grabs and what's in the queue, every 5 minutes.
func refreshIndex(c Config) map[string]mediaRef {
	media.Lock()
	if media.index != nil && time.Since(media.indexAt) < 5*time.Minute {
		idx := media.index
		media.Unlock()
		return idx
	}
	media.Unlock()
	idx := map[string]mediaRef{}
	ok := false
	for _, a := range []struct {
		app  string
		conn ArrConn
	}{{"radarr", c.Radarr}, {"sonarr", c.Sonarr}} {
		var q arrHistory
		if arrGet(a.conn, "/api/v3/queue?page=1&pageSize=200", &q) == nil {
			q.add(a.app, idx)
		}
		var h arrHistory
		if arrGet(a.conn, "/api/v3/history?page=1&pageSize=1000&sortKey=date&sortDirection=descending&eventType=1", &h) == nil {
			h.add(a.app, idx)
			ok = true
		}
	}
	media.Lock()
	if ok || media.index == nil {
		media.index = idx
	}
	if ok {
		media.indexAt = time.Now() // a failed look is tried again at the next request
	}
	idx = media.index
	media.Unlock()
	return idx
}

// lookOne: an older download, asked about by its id (a few per request).
// sure: false when Radarr or Sonarr didn't answer (asked again later).
func lookOne(c Config, hash string) (ref mediaRef, found, sure bool) {
	sure = true
	for _, a := range []struct {
		app  string
		conn ArrConn
	}{{"radarr", c.Radarr}, {"sonarr", c.Sonarr}} {
		if a.conn.URL == "" || a.conn.Key == "" {
			continue
		}
		var h arrHistory
		if arrGet(a.conn, "/api/v3/history?page=1&pageSize=5&downloadId="+hash, &h) != nil {
			sure = false
			continue
		}
		idx := map[string]mediaRef{}
		h.add(a.app, idx)
		if r, ok := idx[hash]; ok {
			return r, true, true
		}
	}
	return mediaRef{}, false, sure
}

func describe(c Config, r mediaRef) (mediaInfo, bool) {
	media.Lock()
	if media.movies == nil {
		media.movies, media.series, media.episodes = map[int]mediaInfo{}, map[int]mediaInfo{}, map[int][3]any{}
	}
	m, okM := media.movies[r.id]
	s, okS := media.series[r.id]
	e, okE := media.episodes[r.episode]
	media.Unlock()
	var v struct {
		Title string `json:"title"`
		Year  int    `json:"year"`
	}
	if r.app == "radarr" {
		if !okM {
			if arrGet(c.Radarr, "/api/v3/movie/"+strconv.Itoa(r.id), &v) != nil {
				return mediaInfo{}, false
			}
			m = mediaInfo{Kind: "movie", Title: v.Title, Year: v.Year, Poster: fmt.Sprintf("/transmissionist/api/poster/radarr/%d", r.id)}
			media.Lock()
			media.movies[r.id] = m
			media.Unlock()
		}
		return m, true
	}
	if !okS {
		if arrGet(c.Sonarr, "/api/v3/series/"+strconv.Itoa(r.id), &v) != nil {
			return mediaInfo{}, false
		}
		s = mediaInfo{Kind: "episode", Title: v.Title, Year: v.Year, Poster: fmt.Sprintf("/transmissionist/api/poster/sonarr/%d", r.id)}
		media.Lock()
		media.series[r.id] = s
		media.Unlock()
	}
	out := s
	if r.episode > 0 {
		if !okE {
			var ep struct {
				Season  int    `json:"seasonNumber"`
				Episode int    `json:"episodeNumber"`
				Title   string `json:"title"`
			}
			if arrGet(c.Sonarr, "/api/v3/episode/"+strconv.Itoa(r.episode), &ep) == nil {
				e = [3]any{ep.Season, ep.Episode, ep.Title}
				media.Lock()
				media.episodes[r.episode] = e
				media.Unlock()
				okE = true
			}
		}
		if okE {
			out.Season, out.Episode, out.EpTitle = e[0].(int), e[1].(int), e[2].(string)
		}
	} else {
		out.Kind = "series" // a season pack
	}
	return out, true
}

// jellyfinPort: Jellyfin answering on this NAS (its own port), 0 if not.
func jellyfinPort() int {
	media.Lock()
	if time.Since(media.jfAt) < 10*time.Minute {
		p := media.jfPort
		media.Unlock()
		return p
	}
	media.Unlock()
	port := 0
	cl := &http.Client{Timeout: 3 * time.Second}
	if resp, err := cl.Get("http://127.0.0.1:8096/System/Info/Public"); err == nil {
		var v struct {
			Product string `json:"ProductName"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&v)
		resp.Body.Close()
		if strings.Contains(strings.ToLower(v.Product), "jellyfin") {
			port = 8096
		}
	}
	media.Lock()
	media.jfAt, media.jfPort = time.Now(), port
	media.Unlock()
	return port
}

func mediaAPI(w http.ResponseWriter, r *http.Request) {
	c := currentConfig()
	if (c.Radarr.Key == "" || c.Radarr.URL == "") && (c.Sonarr.Key == "" || c.Sonarr.URL == "") {
		writeJSON(w, 200, map[string]any{"items": map[string]any{}, "jellyfin": jellyfinPort(), "off": true})
		return
	}
	var hashes []string
	for _, h := range strings.Split(r.URL.Query().Get("h"), ",") {
		if hashRe.MatchString(h) && len(hashes) < 200 {
			hashes = append(hashes, strings.ToUpper(h))
		}
	}
	idx := refreshIndex(c)
	items := map[string]*mediaInfo{}
	asked := 0
	for _, h := range hashes {
		ref, ok := idx[h]
		if !ok {
			media.Lock()
			if media.missed == nil {
				media.missed, media.found = map[string]time.Time{}, map[string]mediaRef{}
			}
			ref, ok = media.found[h]
			media.Unlock()
		}
		if !ok {
			media.Lock()
			at, tried := media.missed[h]
			media.Unlock()
			if tried && time.Since(at) < 6*time.Hour {
				items[strings.ToLower(h)] = nil
				continue
			}
			if asked >= 10 {
				continue // not in the answer: the app asks again
			}
			asked++
			var sure bool
			if ref, ok, sure = lookOne(c, h); !ok && !sure {
				continue // Radarr/Sonarr didn't answer: not marked as unknown
			}
			if ok {
				media.Lock()
				if len(media.found) > 5000 {
					media.found = map[string]mediaRef{}
				}
				media.found[h] = ref
				media.Unlock()
			} else {
				media.Lock()
				if len(media.missed) > 5000 {
					media.missed = map[string]time.Time{}
				}
				media.missed[h] = time.Now()
				media.Unlock()
				items[strings.ToLower(h)] = nil
				continue
			}
		}
		if info, ok := describe(c, ref); ok {
			items[strings.ToLower(h)] = &info
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "jellyfin": jellyfinPort()})
}

func postersDir() string { return filepath.Join(varDir, "posters") }

// posterAPI: /transmissionist/api/poster/<radarr|sonarr>/<id>, from the
// copy kept here or fetched from Radarr/Sonarr.
func posterAPI(w http.ResponseWriter, r *http.Request, p string) {
	parts := strings.Split(strings.TrimPrefix(p, "/transmissionist/api/poster/"), "/")
	if len(parts) != 2 || (parts[0] != "radarr" && parts[0] != "sonarr") {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	file := filepath.Join(postersDir(), fmt.Sprintf("%s-%d.jpg", parts[0], id))
	serve := func() bool {
		st, err := os.Stat(file)
		if err != nil || time.Since(st.ModTime()) > 7*24*time.Hour || st.Size() == 0 {
			return false
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=604800")
		http.ServeFile(w, r, file)
		return true
	}
	if serve() {
		return
	}
	c := currentConfig()
	conn := c.Radarr
	if parts[0] == "sonarr" {
		conn = c.Sonarr
	}
	if conn.URL == "" || conn.Key == "" {
		http.NotFound(w, r)
		return
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v3/mediacover/%d/poster-250.jpg", strings.TrimRight(conn.URL, "/"), id), nil)
	req.Header.Set("X-Api-Key", conn.Key)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		http.Error(w, "", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != 200 || !strings.HasPrefix(ct, "image/") {
		http.NotFound(w, r)
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || len(b) == 0 {
		http.Error(w, "", http.StatusBadGateway)
		return
	}
	_ = os.MkdirAll(postersDir(), 0755)
	_ = writeFileAtomic(file, b, 0644)
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=604800")
	w.Write(b)
}
