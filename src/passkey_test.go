package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const pkHost = "jeltz.synology.me:9092"

func pkReq(t *testing.T, path string, body any) *http.Request {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "https://"+pkHost+path, bytes.NewReader(b))
	r.Host = pkHost
	r.TLS = &tls.ConnectionState{}
	r.RemoteAddr = "203.0.113.7:5555"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://"+pkHost)
	return r
}

func authData(rpID string, flags byte, count uint32, credID []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	ad := append([]byte{}, h[:]...)
	ad = append(ad, flags)
	ad = binary.BigEndian.AppendUint32(ad, count)
	if credID != nil {
		ad = append(ad, make([]byte, 16)...)
		ad = binary.BigEndian.AppendUint16(ad, uint16(len(credID)))
		ad = append(ad, credID...)
	}
	return ad
}

func clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": "https://" + pkHost, "crossOrigin": false})
	return b
}

func TestPasskeyAddAndSignIn(t *testing.T) {
	setupDirs(t)
	h, _ := hashPassword("longenough1")
	updateConfig(func(c *Config) error { c.LoginUser, c.LoginHash = "dio", h; return nil })
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	spki, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	credID := []byte("credential-one")
	rp := "jeltz.synology.me"

	// Add (as the signed-in settings page does).
	w := httptest.NewRecorder()
	passkeySettingsAPI(w, pkReq(t, "/transmissionist/api/passkeys/begin", map[string]any{"password": "wrong"}), "/transmissionist/api/passkeys/begin")
	if w.Code != 403 {
		t.Fatalf("added without the password: %d", w.Code)
	}
	w = httptest.NewRecorder()
	passkeySettingsAPI(w, pkReq(t, "/transmissionist/api/passkeys/begin", map[string]any{"password": "longenough1"}), "/transmissionist/api/passkeys/begin")
	var begin struct{ Challenge, RpID string }
	json.Unmarshal(w.Body.Bytes(), &begin)
	if w.Code != 200 || begin.RpID != rp {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	passkeySettingsAPI(w, pkReq(t, "/transmissionist/api/passkeys/finish", map[string]any{
		"clientData": b64u.EncodeToString(clientData("webauthn.create", begin.Challenge)),
		"authData":   b64u.EncodeToString(authData(rp, 0x45, 0, credID)),
		"publicKey":  b64u.EncodeToString(spki), "alg": -7, "name": "iPhone",
	}), "/transmissionist/api/passkeys/finish")
	if w.Code != 200 {
		t.Fatalf("finish: %d %s", w.Code, w.Body)
	}

	signIn := func(id []byte, flags byte, tamper bool) int {
		w := httptest.NewRecorder()
		passkeyLoginAPI(w, pkReq(t, "/auth/passkey/begin", map[string]any{}))
		var b struct{ Challenge string }
		json.Unmarshal(w.Body.Bytes(), &b)
		cd := clientData("webauthn.get", b.Challenge)
		ad := authData(rp, flags, 0, nil)
		h := sha256.Sum256(cd)
		d := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
		sig, _ := ecdsa.SignASN1(rand.Reader, key, d[:])
		if tamper {
			ad[33] = 9
		}
		w = httptest.NewRecorder()
		r := pkReq(t, "/auth/passkey/finish", map[string]any{
			"id": b64u.EncodeToString(id), "clientData": b64u.EncodeToString(cd),
			"authData": b64u.EncodeToString(ad), "signature": b64u.EncodeToString(sig),
		})
		r.URL.Path = "/auth/passkey/finish"
		passkeyLoginAPI(w, r)
		if w.Code == 200 && !strings.Contains(w.Header().Get("Set-Cookie"), "tm_session=") {
			t.Fatal("signed in without a session cookie")
		}
		return w.Code
	}
	if c := signIn(credID, 0x05, false); c != 200 {
		t.Fatalf("good passkey refused: %d", c)
	}
	if c := signIn(credID, 0x05, true); c != 401 {
		t.Fatalf("changed data accepted: %d", c)
	}
	if c := signIn([]byte("someone-else"), 0x05, false); c != 401 {
		t.Fatalf("unknown passkey accepted: %d", c)
	}
	if c := signIn(credID, 0x01, false); c != 401 {
		t.Fatalf("unverified (no Face ID) accepted: %d", c)
	}

	// A challenge works once only.
	w = httptest.NewRecorder()
	passkeyLoginAPI(w, pkReq(t, "/auth/passkey/begin", map[string]any{}))
	var b struct{ Challenge string }
	json.Unmarshal(w.Body.Bytes(), &b)
	if !takeChallenge(b.Challenge, rp, false) || takeChallenge(b.Challenge, rp, false) {
		t.Fatal("a challenge must work exactly once")
	}

	// Not over plain http, not on an IP address.
	r := pkReq(t, "/auth/passkey/begin", map[string]any{})
	r.TLS = nil
	if rpIDFor(r) != "" {
		t.Fatal("passkeys over http")
	}
	r = pkReq(t, "/auth/passkey/begin", map[string]any{})
	r.Host = "91.138.130.157:9092"
	if rpIDFor(r) != "" {
		t.Fatal("passkeys on an IP address")
	}
}
