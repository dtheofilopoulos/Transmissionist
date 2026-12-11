package main

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pbkdf2Iter = 310000

// hashPassword: PBKDF2-SHA256, stored as pbkdf2-sha256$iterations$salt$hash.
func hashPassword(pw string) (string, error) {
	salt := randomHex(16)
	k, err := pbkdf2.Key(sha256.New, pw, []byte(salt), pbkdf2Iter, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iter, salt, base64.RawStdEncoding.EncodeToString(k)), nil
}

func checkPassword(stored, pw string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(p[1])
	if err != nil || iter < 1000 || iter > 10000000 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(p[3])
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, []byte(p[2]), iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// Session cookies: "user:expiry.hmac", the same format the old proxy.py
// used, so sessions made there stay valid when the secret is carried over.
func mac(secret, payload string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil))
}

func makeToken(c Config, ttl time.Duration) string {
	payload := fmt.Sprintf("%s:%d", c.LoginUser, time.Now().Add(ttl).Unix())
	return payload + "." + mac(c.Secret, payload)
}

func validToken(c Config, token string) bool {
	if c.LoginUser == "" || token == "" {
		return false
	}
	i := strings.LastIndex(token, ".")
	if i < 0 {
		return false
	}
	payload, sum := token[:i], token[i+1:]
	if !hmac.Equal([]byte(sum), []byte(mac(c.Secret, payload))) {
		return false
	}
	j := strings.LastIndex(payload, ":")
	if j < 0 {
		return false
	}
	exp, err := strconv.ParseInt(payload[j+1:], 10, 64)
	if err != nil {
		return false
	}
	return payload[:j] == c.LoginUser && exp > time.Now().Unix()
}

// Failed sign-ins: at most 5 per address in 5 minutes.
const (
	maxFails   = 5
	failWindow = 5 * time.Minute
)

type failTable struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

var fails = &failTable{m: map[string][]time.Time{}}

func (f *failTable) recent(ip string, now time.Time) []time.Time {
	var keep []time.Time
	for _, t := range f.m[ip] {
		if now.Sub(t) < failWindow {
			keep = append(keep, t)
		}
	}
	return keep
}

// reserve counts a try before it is checked, so parallel guesses can't
// slip past the limit. false: over the limit.
func (f *failTable) reserve(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for k := range f.m {
		if len(f.recent(k, now)) == 0 {
			delete(f.m, k)
		}
	}
	r := f.recent(ip, now)
	if len(r) >= maxFails {
		return false
	}
	f.m[ip] = append(r, now)
	return true
}

// release takes back the try reserve counted, when it was right.
func (f *failTable) release(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.m[ip]; len(r) > 0 {
		f.m[ip] = r[:len(r)-1]
	}
}

// At most two password checks at a time: each takes a fraction of a second
// of CPU on purpose, and they shouldn't be usable to tie up the NAS.
var pwSlots = make(chan struct{}, 2)

func checkPasswordLimited(stored, pw string) bool {
	pwSlots <- struct{}{}
	defer func() { <-pwSlots }()
	return checkPassword(stored, pw)
}

func (f *failTable) limited(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	// Forget addresses with nothing recent, so scanners don't grow the table.
	for k := range f.m {
		if len(f.recent(k, now)) == 0 {
			delete(f.m, k)
		}
	}
	return len(f.recent(ip, now)) >= maxFails
}

func (f *failTable) add(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	f.m[ip] = append(f.recent(ip, now), now)
}

func (f *failTable) clear(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, ip)
}
