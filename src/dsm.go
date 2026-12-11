package main

import (
	"crypto/subtle"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The settings in DSM's own window (main menu → Transmissionist): the page
// comes from DSM, and its requests reach here through ui/index.cgi, which
// runs DSM's own sign-in check and proves it with a key only it and this
// program can read (both run as the package's user). DSM administrators
// only.

func cgiKeyPath() string { return filepath.Join(varDir, "cgi.key") }

var cgiKeyVal struct {
	sync.Mutex
	v string
}

func writeCGIKey() {
	k := randomHex(24)
	if err := writeFileAtomic(cgiKeyPath(), []byte(k+"\n"), 0600); err != nil {
		log.Printf("settings window key: %v", err)
		return
	}
	cgiKeyVal.Lock()
	cgiKeyVal.v = k
	cgiKeyVal.Unlock()
}

func cgiKey() string {
	cgiKeyVal.Lock()
	defer cgiKeyVal.Unlock()
	return cgiKeyVal.v
}

func fromDSMWindow(r *http.Request) bool {
	if !fromThisNAS(r) || r.Header.Get("Forwarded") != "" {
		return false
	}
	u, k := r.Header.Get("X-Dsm-User"), r.Header.Get("X-Tm-Key")
	key := cgiKey()
	if u == "" || k == "" || key == "" || subtle.ConstantTimeCompare([]byte(k), []byte(key)) != 1 {
		return false
	}
	return adminCached(u)
}

// One request asks several times; the answer is kept a few seconds.
var adminSeen struct {
	sync.Mutex
	m map[string]adminAnswer
}

type adminAnswer struct {
	ok bool
	at time.Time
}

func adminCached(u string) bool {
	adminSeen.Lock()
	if a, ok := adminSeen.m[u]; ok && time.Since(a.at) < 10*time.Second {
		adminSeen.Unlock()
		return a.ok
	}
	adminSeen.Unlock()
	ok := isDSMAdmin(u)
	if !ok {
		log.Printf("settings window: %s isn't in DSM's administrators group", trimForLog(u))
	}
	adminSeen.Lock()
	if adminSeen.m == nil || len(adminSeen.m) > 256 {
		adminSeen.m = map[string]adminAnswer{}
	}
	adminSeen.m[u] = adminAnswer{ok, time.Now()}
	adminSeen.Unlock()
	return ok
}

// isDSMAdmin: is the DSM user in the administrators group?
func isDSMAdmin(user string) bool {
	if user == "" || strings.HasPrefix(user, "-") || strings.ContainsAny(user, " \n:,") {
		return false
	}
	b, _ := os.ReadFile(groupFile)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 4 && f[0] == "administrators" {
			for _, m := range strings.Split(f[3], ",") {
				if strings.EqualFold(strings.TrimSpace(m), user) {
					return true
				}
			}
		}
	}
	// Directory (LDAP/AD) users and other setups /etc/group doesn't list.
	if out, err := exec.Command("id", "-Gn", user).Output(); err == nil {
		for _, g := range strings.Fields(string(out)) {
			if g == "administrators" {
				return true
			}
		}
	}
	return false
}

var groupFile = "/etc/group"
