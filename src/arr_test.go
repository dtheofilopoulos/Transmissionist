package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A Radarr stand-in with one old tag_subs.py entry.
func fakeArr(t *testing.T, existing []map[string]any) (*httptest.Server, *[]map[string]any) {
	var mu sync.Mutex
	list := existing
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v3/notification":
			json.NewEncoder(w).Encode(list)
		case r.Method == "POST" && r.URL.Path == "/api/v3/notification":
			var n map[string]any
			json.NewDecoder(r.Body).Decode(&n)
			n["id"] = float64(len(list) + 10)
			list = append(list, n)
			w.WriteHeader(201)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v3/notification/"):
			var n map[string]any
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &n)
			for i := range list {
				if list[i]["id"] == n["id"] {
					list[i] = n
				}
			}
			w.WriteHeader(202)
		default:
			w.WriteHeader(404)
		}
	}))
	return srv, &list
}

func TestConnectArrReplacesTagSubs(t *testing.T) {
	setupDirs(t)
	old := map[string]any{"id": float64(3), "name": "subs", "implementation": "CustomScript", "onDownload": true,
		"fields": []any{map[string]any{"name": "path", "value": "/volume1/Public/Transmissionic/tag_subs.py"}}}
	srv, list := fakeArr(t, []map[string]any{old})
	defer srv.Close()
	msg, err := connectArr("Radarr", ArrConn{URL: srv.URL, Key: "k"})
	if err != nil || !strings.Contains(msg, "tag_subs.py") {
		t.Fatalf("%q %v", msg, err)
	}
	if len(*list) != 1 || fieldValue((*list)[0], "path") != hookScriptPath() || (*list)[0]["onUpgrade"] != true {
		t.Fatalf("%v", *list)
	}
	// Again: already there, nothing added.
	if msg, err := connectArr("Radarr", ArrConn{URL: srv.URL, Key: "k"}); err != nil || msg != "Already set up." || len(*list) != 1 {
		t.Fatalf("%q %v %d", msg, err, len(*list))
	}
	if _, err := connectArr("Radarr", ArrConn{URL: srv.URL, Key: "bad"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("bad key: %v", err)
	}
}

func TestConnectArrAdds(t *testing.T) {
	setupDirs(t)
	srv, list := fakeArr(t, nil)
	defer srv.Close()
	if _, err := connectArr("Sonarr", ArrConn{URL: srv.URL, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	if len(*list) != 1 || (*list)[0]["implementation"] != "CustomScript" || fieldValue((*list)[0], "path") != hookScriptPath() {
		t.Fatalf("%v", *list)
	}
}
