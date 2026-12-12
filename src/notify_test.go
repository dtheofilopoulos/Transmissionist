package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDoneWatch(t *testing.T) {
	d := &doneWatch{}
	old := rpcTorrent{Hash: "b", Name: "B", Left: 0, Size: 10, Done: 500}
	if f := d.check([]rpcTorrent{{Hash: "a", Name: "A", Left: 5, Size: 10}, old}, 1000); len(f) != 0 {
		t.Fatal("first look reported", f)
	}
	f := d.check([]rpcTorrent{
		{Hash: "a", Name: "A", Left: 0, Size: 10, Done: 1010}, // finished
		old, // long done
		{Hash: "c", Name: "C", Left: 0, Size: 10, Done: 1020}, // added and finished between looks
		{Hash: "v", Name: "V", Left: 0, Size: 10, Done: 100},  // re-checked: old finish time
	}, 1030)
	if len(f) != 2 || f[0] != "A" || f[1] != "C" {
		t.Fatal("want A and C, got", f)
	}
	if f := d.check([]rpcTorrent{{Hash: "a", Name: "A", Left: 0, Size: 10, Done: 1010}}, 1060); len(f) != 0 {
		t.Fatal("reported twice", f)
	}
}

func TestNotifyHookAndAdopt(t *testing.T) {
	setupDirs(t)
	push = &pushStore{}
	writeNotifyKey()
	srv := httptest.NewServer(http.HandlerFunc(handle))
	defer srv.Close()
	post := func(path, key, body string) int {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("X-Tm-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	key := notifyKeyVal.v
	if c := post("/transmissionist/hook/notify", "", `{"title":"x"}`); c != 403 {
		t.Fatal("no key:", c)
	}
	if c := post("/transmissionist/hook/notify", "wrong", `{"title":"x"}`); c != 403 {
		t.Fatal("wrong key:", c)
	}
	if c := post("/transmissionist/hook/notify", key, `{"title":"VPN back on","body":"ok"}`); c != 200 {
		t.Fatal("good key:", c) // no devices yet: nothing to send, fine
	}
	// Adopting NordVPN's devices, with its key.
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	sub := `{"endpoint":"https://web.push.apple.com/x","p256dh":"` + b64u.EncodeToString(ua.PublicKey().Bytes()) + `","auth":"` + b64u.EncodeToString(make([]byte, 16)) + `"}`
	d := make([]byte, 32)
	d[31] = 7
	if c := post("/transmissionist/hook/push-import", key, `{"d":"`+b64u.EncodeToString(d)+`","subs":[`+sub+`]}`); c != 200 || push.Count() != 1 {
		t.Fatal("adopt:", c, push.Count())
	}
	want := b64u.EncodeToString(pubBytes(&keyFromD(d).PublicKey))
	if k, _ := push.PublicKey(); k != want {
		t.Fatal("key not taken over")
	}
	// The same hand-over again (its answer lost): taken, nothing doubled.
	if took, _ := push.Adopt(d, nil); took {
		t.Fatal("empty hand-over taken")
	}
	d7 := append([]byte(nil), d...)
	if c := post("/transmissionist/hook/push-import", key, `{"d":"`+b64u.EncodeToString(d7)+`","subs":[`+sub+`]}`); c != 200 || push.Count() != 1 {
		t.Fatal("repeat:", c, push.Count())
	}
	// A hand-over with another key doesn't replace devices signed up here.
	d[31] = 9
	post("/transmissionist/hook/push-import", key, `{"d":"`+b64u.EncodeToString(d)+`","subs":[`+sub+`]}`)
	if k, _ := push.PublicKey(); k != want {
		t.Fatal("key replaced")
	}
	if !nordvpnHandsOver() {
		t.Fatal("hand-over not noticed")
	}
}

func TestTransmissionTorrents(t *testing.T) {
	setupDirs(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("X-Transmission-Session-Id") != "s1" {
			w.Header().Set("X-Transmission-Session-Id", "s1")
			w.WriteHeader(409)
			return
		}
		if u, p, _ := r.BasicAuth(); u != "dt" || p != "pw" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"result":"success","arguments":{"torrents":[{"hashString":"h","name":"N","leftUntilDone":0,"sizeWhenDone":5}]}}`))
	}))
	defer srv.Close()
	updateConfig(func(c *Config) error {
		c.TransmissionURL = srv.URL
		c.TransmissionUser = "dt"
		c.TransmissionPassword = "pw"
		return nil
	})
	rpcSession = &sessionID{}
	ts, err := transmissionTorrents()
	if err != nil || len(ts) != 1 || ts[0].Name != "N" {
		t.Fatal(ts, err)
	}
	if _, err := transmissionTorrents(); err != nil || calls != 3 {
		t.Fatal("session id not kept", calls, err)
	}
}
