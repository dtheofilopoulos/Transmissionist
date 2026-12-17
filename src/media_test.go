package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMediaFromRadarrAndSonarr(t *testing.T) {
	setupDirs(t)
	const mh, eh, old = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccccccccccccccccccccccc"
	arr := func(kind string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Api-Key") != "k" {
				w.WriteHeader(401)
				return
			}
			p := r.URL.Path
			switch {
			case p == "/api/v3/queue":
				w.Write([]byte(`{"records":[]}`))
			case p == "/api/v3/history" && r.URL.Query().Get("downloadId") == strings.ToUpper(old) && kind == "radarr":
				w.Write([]byte(`{"records":[{"downloadId":"` + strings.ToUpper(old) + `","movieId":7}]}`))
			case p == "/api/v3/history" && r.URL.Query().Get("downloadId") != "":
				w.Write([]byte(`{"records":[]}`))
			case p == "/api/v3/history" && kind == "radarr":
				w.Write([]byte(`{"records":[{"downloadId":"` + strings.ToUpper(mh) + `","movieId":3}]}`))
			case p == "/api/v3/history":
				w.Write([]byte(`{"records":[{"downloadId":"` + strings.ToUpper(eh) + `","seriesId":5,"episodeId":51}]}`))
			case p == "/api/v3/movie/3":
				w.Write([]byte(`{"title":"Arrival","year":2016}`))
			case p == "/api/v3/movie/7":
				w.Write([]byte(`{"title":"Old One","year":1999}`))
			case p == "/api/v3/series/5":
				w.Write([]byte(`{"title":"The Simpsons","year":1989}`))
			case p == "/api/v3/episode/51":
				w.Write([]byte(`{"seasonNumber":38,"episodeNumber":11,"title":"Pilot"}`))
			case strings.HasPrefix(p, "/api/v3/mediacover/"):
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write([]byte("JPEG"))
			default:
				w.WriteHeader(404)
			}
		}))
	}
	rs, ss := arr("radarr"), arr("sonarr")
	defer rs.Close()
	defer ss.Close()
	updateConfig(func(c *Config) error {
		c.Radarr = ArrConn{rs.URL, "k"}
		c.Sonarr = ArrConn{ss.URL, "k"}
		return nil
	})
	media.index, media.missed, media.found, media.movies = nil, nil, nil, nil
	media.jfAt = time.Now() // no Jellyfin probe in tests

	w := httptest.NewRecorder()
	mediaAPI(w, httptest.NewRequest("GET", "/transmissionist/api/media?h="+mh+","+eh+","+old+",dddddddddddddddddddddddddddddddddddddddd,bad", nil))
	var out struct {
		Items map[string]*mediaInfo `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err, w.Body)
	}
	if m := out.Items[mh]; m == nil || m.Title != "Arrival" || m.Kind != "movie" || m.Poster != "/transmissionist/api/poster/radarr/3" {
		t.Fatalf("movie: %+v", m)
	}
	if e := out.Items[eh]; e == nil || e.Title != "The Simpsons" || e.Season != 38 || e.Episode != 11 {
		t.Fatalf("episode: %+v", e)
	}
	if o := out.Items[old]; o == nil || o.Title != "Old One" {
		t.Fatalf("older download, asked one by one: %+v", o)
	}
	if v, ok := out.Items["dddddddddddddddddddddddddddddddddddddddd"]; !ok || v != nil {
		t.Fatal("an unknown hash should come back as null")
	}
	w = httptest.NewRecorder()
	posterAPI(w, httptest.NewRequest("GET", "/transmissionist/api/poster/radarr/3", nil), "/transmissionist/api/poster/radarr/3")
	if w.Code != 200 || w.Body.String() != "JPEG" {
		t.Fatalf("poster: %d %q", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	posterAPI(w, httptest.NewRequest("GET", "/transmissionist/api/poster/radarr/../x", nil), "/transmissionist/api/poster/radarr/../x")
	if w.Code != 404 {
		t.Fatalf("odd poster path: %d", w.Code)
	}
}
