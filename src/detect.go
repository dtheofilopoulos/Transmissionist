package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Radarr and Sonarr on this NAS: found by their running process (as a
// Synology package, in Docker, or plain), and their address by asking the
// ports that listen here which one answers as them. Only what is found (or
// already set up) is shown in the settings.

type arrFound struct {
	Running bool   `json:"running"`
	URL     string `json:"url,omitempty"`
}

var (
	detectMu   sync.Mutex
	detectAt   time.Time
	detectLast map[string]arrFound
	procRoot   = "/proc"
)

var arrDefaults = map[string]int{"radarr": 7878, "sonarr": 8989}

func detectArr() map[string]arrFound {
	detectMu.Lock()
	defer detectMu.Unlock()
	if detectLast != nil && time.Since(detectAt) < time.Minute {
		return detectLast
	}
	out := map[string]arrFound{}
	running := runningApps()
	var ports []int
	if len(running) > 0 {
		ports = listeningPorts()
	}
	for app := range running {
		f := arrFound{Running: true}
		cands := []int{arrDefaults[app]}
		for _, p := range ports {
			if p != arrDefaults[app] {
				cands = append(cands, p)
			}
		}
		if u := findArrPort(app, cands); u != "" {
			f.URL = u
		}
		out[app] = f
	}
	detectLast, detectAt = out, time.Now()
	return out
}

// runningApps: radarr and sonarr processes, by name or command line.
func runningApps() map[string]bool {
	found := map[string]bool{}
	dirs, _ := filepath.Glob(filepath.Join(procRoot, "[0-9]*"))
	for _, d := range dirs {
		comm, _ := os.ReadFile(filepath.Join(d, "comm"))
		cmd, _ := os.ReadFile(filepath.Join(d, "cmdline"))
		s := strings.ToLower(string(comm) + " " + strings.ReplaceAll(string(cmd), "\x00", " "))
		for app := range arrDefaults {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(comm))), app) ||
				strings.Contains(s, "/"+app+" ") || strings.Contains(s, app+".dll") || strings.Contains(s, "/"+app+"/bin/") {
				found[app] = true
			}
		}
	}
	return found
}

// listeningPorts: TCP ports listening on this NAS (all addresses or the
// loopback), from /proc/net/tcp and tcp6.
func listeningPorts() []int {
	seen := map[int]bool{}
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		fh, err := os.Open(filepath.Join(procRoot, f))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan() // header
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 || fields[3] != "0A" { // LISTEN
				continue
			}
			addr := fields[1]
			i := strings.LastIndex(addr, ":")
			if i < 0 {
				continue
			}
			host, portHex := addr[:i], addr[i+1:]
			if strings.Trim(host, "0") != "" && host != "0100007F" && host != "00000000000000000000000001000000" {
				continue // a specific other address
			}
			if p, err := strconv.ParseInt(portHex, 16, 32); err == nil && p > 0 {
				seen[int(p)] = true
			}
		}
		fh.Close()
	}
	var out []int
	for p := range seen {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

// findArrPort: the first port whose page says it is this app.
func findArrPort(app string, ports []int) string {
	cl := &http.Client{Timeout: 800 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	type res struct {
		i   int
		url string
	}
	results := make(chan res, len(ports))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, p := range ports {
		if p == currentConfig().Port {
			continue
		}
		wg.Add(1)
		go func(i, p int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			u := fmt.Sprintf("http://127.0.0.1:%d", p)
			resp, err := cl.Get(u + "/")
			if err != nil {
				return
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			resp.Body.Close()
			// A UrlBase answers / with a redirect to itself.
			if loc := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && strings.HasPrefix(loc, "/") {
				if r2, err := cl.Get(u + loc); err == nil {
					b, _ = io.ReadAll(io.LimitReader(r2.Body, 32*1024))
					r2.Body.Close()
					u += strings.TrimRight(loc, "/")
				}
			}
			if strings.Contains(strings.ToLower(string(b)), "<title>"+app) {
				results <- res{i, u}
			}
		}(i, p)
	}
	wg.Wait()
	close(results)
	best := res{i: 1 << 30}
	for r := range results {
		if r.i < best.i {
			best = r
		}
	}
	return best.url
}
