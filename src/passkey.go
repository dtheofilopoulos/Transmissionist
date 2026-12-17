package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Passkeys: signing in with Face ID, Touch ID or a security key instead of
// the password (WebAuthn). A passkey belongs to the address it was added on
// (jeltz.synology.me, say): the browser offers it there only. Added from the
// settings page once signed in; used on the sign-in page. The NAS keeps only
// each passkey's public key: nothing in passkeys.json lets anyone sign in.

type passkey struct {
	ID       string    `json:"id"`      // credential ID, base64url
	Key      string    `json:"key"`     // public key, PKIX DER, base64
	Alg      int       `json:"alg"`     // COSE algorithm
	RPID     string    `json:"rp_id"`   // the address it belongs to
	Name     string    `json:"name"`    // what the person called it
	Created  time.Time `json:"created"` //
	LastUsed time.Time `json:"last_used,omitempty"`
	Count    uint32    `json:"count"` // the authenticator's counter
}

func passkeysPath() string { return filepath.Join(varDir, "passkeys.json") }

var pk struct {
	sync.Mutex
	challenges map[string]pkChallenge
}

type pkChallenge struct {
	expires time.Time
	rpID    string
	create  bool
}

func loadPasskeys() []passkey {
	b, err := os.ReadFile(passkeysPath())
	if err != nil {
		return nil
	}
	var list []passkey
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return list
}

func savePasskeys(list []passkey) error {
	if list == nil {
		list = []passkey{}
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	return writeFileAtomic(passkeysPath(), b, 0600)
}

// rpIDFor: the address passkeys belong to on this request, or "" where
// passkeys can't be used (an IP address, plain http, a name without a dot).
func rpIDFor(r *http.Request) string {
	if !isHTTPS(r) {
		return ""
	}
	h := r.Host
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "" || net.ParseIP(h) != nil || !strings.Contains(h, ".") || h == "localhost" {
		return ""
	}
	return h
}

func newChallenge(rpID string, create bool) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	c := b64u.EncodeToString(b)
	pk.Lock()
	defer pk.Unlock()
	if pk.challenges == nil {
		pk.challenges = map[string]pkChallenge{}
	}
	now := time.Now()
	for k, v := range pk.challenges {
		if now.After(v.expires) {
			delete(pk.challenges, k)
		}
	}
	// Flooded: the oldest goes (so sign-in can't be blocked for everyone).
	for len(pk.challenges) >= 1000 {
		var oldK string
		var oldT time.Time
		for k, v := range pk.challenges {
			if oldK == "" || v.expires.Before(oldT) {
				oldK, oldT = k, v.expires
			}
		}
		delete(pk.challenges, oldK)
	}
	// Sign-in: the page asks once when it opens (for the suggestions in the
	// name field), so its challenge lasts longer than adding one's.
	ttl := 15 * time.Minute
	if create {
		ttl = 3 * time.Minute
	}
	pk.challenges[c] = pkChallenge{now.Add(ttl), rpID, create}
	return c
}

// takeChallenge: a challenge given out for this address and purpose, once.
func takeChallenge(c, rpID string, create bool) bool {
	pk.Lock()
	defer pk.Unlock()
	v, ok := pk.challenges[c]
	delete(pk.challenges, c)
	return ok && v.rpID == rpID && v.create == create && time.Now().Before(v.expires)
}

// clientData checks what the browser signed: the kind of request, the
// challenge and the page's address.
func checkClientData(raw []byte, typ, rpID string, r *http.Request, create bool) error {
	var cd struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &cd); err != nil {
		return errors.New("bad client data")
	}
	if cd.Type != typ {
		return errors.New("wrong kind of request")
	}
	if cd.CrossOrigin {
		return errors.New("asked from another site")
	}
	if cd.Origin != "https://"+r.Host {
		return errors.New("asked from another address")
	}
	if !takeChallenge(cd.Challenge, rpID, create) {
		return errExpired
	}
	return nil
}

// authData: rpIdHash(32) flags(1) count(4) [attested data].
func checkAuthData(ad []byte, rpID string) (flags byte, count uint32, err error) {
	if len(ad) < 37 {
		return 0, 0, errors.New("short authenticator data")
	}
	want := sha256.Sum256([]byte(rpID))
	if !bytes.Equal(ad[:32], want[:]) {
		return 0, 0, errors.New("passkey for another address")
	}
	flags = ad[32]
	if flags&0x01 == 0 {
		return 0, 0, errors.New("no user presence")
	}
	if flags&0x04 == 0 {
		return 0, 0, errors.New("not verified (Face ID, Touch ID or PIN)")
	}
	return flags, binary.BigEndian.Uint32(ad[33:37]), nil
}

func verifySig(p passkey, signed, sig []byte) bool {
	der, err := base64.StdEncoding.DecodeString(p.Key)
	if err != nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if p.Alg != -7 {
			return false
		}
		h := sha256.Sum256(signed)
		return ecdsa.VerifyASN1(k, h[:], sig)
	case *rsa.PublicKey:
		if p.Alg != -257 {
			return false
		}
		h := sha256.Sum256(signed)
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil
	case ed25519.PublicKey:
		return p.Alg == -8 && ed25519.Verify(k, signed, sig)
	}
	return false
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(v)
}

// passkeyLoginAPI: /auth/passkey/begin and /auth/passkey/finish, open to
// everyone (that's signing in), limited like the password.
func passkeyLoginAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !sameOrigin(r) {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	rpID := rpIDFor(r)
	c := currentConfig()
	if rpID == "" || c.LoginUser == "" {
		writeJSON(w, 404, map[string]string{"error": "no_passkeys_here"})
		return
	}
	switch r.URL.Path {
	case "/auth/passkey/begin":
		if fails.limited(clientIP(r)) {
			writeJSON(w, 429, map[string]string{"error": "rate_limited"})
			return
		}
		ch := newChallenge(rpID, false)
		if ch == "" {
			writeJSON(w, 503, map[string]string{"error": "busy"})
			return
		}
		has := false
		for _, p := range loadPasskeys() {
			if p.RPID == rpID {
				has = true
			}
		}
		// The passkeys themselves aren't listed: the browser offers the
		// ones it has for this address, so nothing about them is told to
		// someone who isn't signed in.
		writeJSON(w, 200, map[string]any{"challenge": ch, "rpId": rpID, "any": has})
	case "/auth/passkey/finish":
		passkeyFinish(w, r, rpID, c)
	default:
		writeJSON(w, 404, nil)
	}
}

func passkeyFinish(w http.ResponseWriter, r *http.Request, rpID string, c Config) {
	ip := clientIP(r)
	if !fails.reserve(ip) {
		writeJSON(w, 429, map[string]string{"error": "rate_limited"})
		return
	}
	var in struct {
		ID, ClientData, AuthData, Signature string
		Remember                            bool
	}
	refuse := func(why string) {
		time.Sleep(400 * time.Millisecond)
		log.Printf("passkey sign-in refused from %s: %s", ip, why)
		writeJSON(w, 401, map[string]string{"error": "invalid_passkey"})
	}
	if readJSON(r, &in) != nil {
		refuse("bad request")
		return
	}
	cd, err1 := b64any(in.ClientData)
	ad, err2 := b64any(in.AuthData)
	sig, err3 := b64any(in.Signature)
	if err1 != nil || err2 != nil || err3 != nil {
		refuse("bad encoding")
		return
	}
	if err := checkClientData(cd, "webauthn.get", rpID, r, false); err != nil {
		if err == errExpired {
			// The page sat open too long (or the NAS restarted): not a
			// wrong try; the page asks again.
			fails.release(ip)
			writeJSON(w, 401, map[string]string{"error": "expired"})
			return
		}
		refuse(err.Error())
		return
	}
	_, count, err := checkAuthData(ad, rpID)
	if err != nil {
		refuse(err.Error())
		return
	}
	idb, err := b64any(in.ID)
	if err != nil {
		refuse("bad id")
		return
	}
	id := b64u.EncodeToString(idb)
	pkFile.Lock()
	defer pkFile.Unlock()
	list := loadPasskeys()
	i := -1
	for j, p := range list {
		if p.RPID == rpID && p.ID == id {
			i = j
		}
	}
	if i < 0 {
		refuse("unknown passkey")
		return
	}
	h := sha256.Sum256(cd)
	if !verifySig(list[i], append(append([]byte{}, ad...), h[:]...), sig) {
		refuse("signature doesn't match")
		return
	}
	// A counter that went backwards means a copied key (passkeys synced
	// through iCloud always send 0, which is fine).
	if count != 0 || list[i].Count != 0 {
		if count <= list[i].Count {
			refuse("counter went backwards: the passkey may have been copied")
			return
		}
	}
	list[i].Count = count
	list[i].LastUsed = time.Now().UTC()
	_ = savePasskeys(list)
	fails.clear(ip)
	ttl := time.Duration(c.SessionHours) * time.Hour
	maxAge := 0
	if in.Remember {
		ttl = time.Duration(c.RememberDays) * 24 * time.Hour
		maxAge = int(ttl.Seconds())
	}
	setSession(w, r, makeToken(c, ttl), maxAge)
	log.Printf("signed in with the passkey %q from %s", list[i].Name, ip)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

var pkFile sync.Mutex

var errExpired = errors.New("expired or unknown challenge")

// passkeySettingsAPI: listing, adding and removing passkeys (signed in).
func passkeySettingsAPI(w http.ResponseWriter, r *http.Request, p string) {
	rpID := rpIDFor(r)
	c := currentConfig()
	if r.Method == http.MethodPost && !sameOrigin(r) {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	switch {
	case p == "/transmissionist/api/passkeys" && r.Method == http.MethodGet:
		type item struct {
			ID       string    `json:"id"`
			Name     string    `json:"name"`
			RPID     string    `json:"rpId"`
			Created  time.Time `json:"created"`
			LastUsed time.Time `json:"lastUsed"`
		}
		out := []item{}
		for _, k := range loadPasskeys() {
			out = append(out, item{k.ID, k.Name, k.RPID, k.Created, k.LastUsed})
		}
		writeJSON(w, 200, map[string]any{"passkeys": out, "here": rpID, "user": c.LoginUser})
	case p == "/transmissionist/api/passkeys/begin" && r.Method == http.MethodPost:
		if rpID == "" || c.LoginUser == "" {
			writeJSON(w, 400, map[string]string{"error": "Passkeys work over https on a name (like your DDNS name), with a sign-in set."})
			return
		}
		// The password first: with no sign-in at home, anyone on the home
		// network could otherwise add a passkey of theirs.
		var in struct {
			Password string `json:"password"`
		}
		_ = readJSON(r, &in)
		ip := clientIP(r)
		if !fails.reserve(ip) {
			writeJSON(w, 429, map[string]string{"error": "Too many tries: wait a few minutes."})
			return
		}
		if c.LoginHash == "" || !checkPasswordLimited(c.LoginHash, in.Password) {
			time.Sleep(400 * time.Millisecond)
			log.Printf("passkey not added from %s: wrong password", ip)
			writeJSON(w, 403, map[string]string{"error": "The password isn't right."})
			return
		}
		fails.release(ip)
		ch := newChallenge(rpID, true)
		if ch == "" {
			writeJSON(w, 503, map[string]string{"error": "busy"})
			return
		}
		var exclude []string
		for _, k := range loadPasskeys() {
			if k.RPID == rpID {
				exclude = append(exclude, k.ID)
			}
		}
		uid := sha256.Sum256([]byte("transmissionist:" + c.LoginUser))
		writeJSON(w, 200, map[string]any{
			"challenge": ch, "rpId": rpID, "rpName": "Transmissionist",
			"userId": b64u.EncodeToString(uid[:16]), "userName": c.LoginUser, "exclude": exclude,
		})
	case p == "/transmissionist/api/passkeys/finish" && r.Method == http.MethodPost:
		if rpID == "" {
			writeJSON(w, 400, map[string]string{"error": "not here"})
			return
		}
		var in struct {
			ClientData, AuthData, PublicKey string
			Alg                             int
			Name                            string
		}
		if readJSON(r, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request"})
			return
		}
		cd, err1 := b64any(in.ClientData)
		ad, err2 := b64any(in.AuthData)
		pub, err3 := b64any(in.PublicKey)
		if err1 != nil || err2 != nil || err3 != nil {
			writeJSON(w, 400, map[string]string{"error": "bad encoding"})
			return
		}
		if err := checkClientData(cd, "webauthn.create", rpID, r, true); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		flags, count, err := checkAuthData(ad, rpID)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		// Attested credential data: aaguid(16) length(2) id(length) key(COSE).
		if flags&0x40 == 0 || len(ad) < 55 {
			writeJSON(w, 400, map[string]string{"error": "no passkey in the answer"})
			return
		}
		n := int(binary.BigEndian.Uint16(ad[53:55]))
		if n == 0 || n > 1023 || len(ad) < 55+n {
			writeJSON(w, 400, map[string]string{"error": "bad passkey id"})
			return
		}
		id := b64u.EncodeToString(ad[55 : 55+n])
		k, err := x509.ParsePKIXPublicKey(pub)
		ok := err == nil
		switch k.(type) {
		case *ecdsa.PublicKey:
			ok = ok && in.Alg == -7
		case *rsa.PublicKey:
			ok = ok && in.Alg == -257
		case ed25519.PublicKey:
			ok = ok && in.Alg == -8
		default:
			ok = false
		}
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "this kind of passkey isn't supported"})
			return
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = "Passkey"
		}
		if len(name) > 60 {
			name = name[:60]
		}
		pkFile.Lock()
		defer pkFile.Unlock()
		list := loadPasskeys()
		for _, x := range list {
			if x.ID == id && x.RPID == rpID {
				writeJSON(w, 409, map[string]string{"error": "This passkey is already added."})
				return
			}
		}
		if len(list) >= 20 {
			writeJSON(w, 400, map[string]string{"error": "20 passkeys at most: remove one first."})
			return
		}
		list = append(list, passkey{ID: id, Key: base64.StdEncoding.EncodeToString(pub), Alg: in.Alg,
			RPID: rpID, Name: name, Created: time.Now().UTC(), Count: count})
		if err := savePasskeys(list); err != nil {
			writeJSON(w, 500, map[string]string{"error": "couldn't save it"})
			return
		}
		log.Printf("passkey %q added for %s", name, rpID)
		writeJSON(w, 200, map[string]bool{"ok": true})
	case p == "/transmissionist/api/passkeys/remove" && r.Method == http.MethodPost:
		var in struct{ ID string }
		if readJSON(r, &in) != nil {
			writeJSON(w, 400, nil)
			return
		}
		pkFile.Lock()
		defer pkFile.Unlock()
		list := loadPasskeys()
		out := list[:0]
		for _, x := range list {
			if x.ID != in.ID {
				out = append(out, x)
			}
		}
		_ = savePasskeys(out)
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		writeJSON(w, 404, nil)
	}
}
