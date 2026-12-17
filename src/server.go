package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func logPath() string { return filepath.Join(varDir, "transmissionist.log") }

// rotatingWriter keeps the log under about 1 MB (plus one older file).
type rotatingWriter struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil || w.size > 1<<20 {
		if w.f != nil {
			w.f.Close()
			os.Rename(w.path, w.path+".1")
		}
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
		if err != nil {
			return len(p), nil
		}
		st, _ := f.Stat()
		w.f, w.size = f, st.Size()
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func setupLog() {
	os.MkdirAll(varDir, 0755)
	if os.Getenv("TRANSMISSIONIST_LOG_STDERR") != "" {
		return
	}
	log.SetOutput(&rotatingWriter{path: logPath()})
}

func serve() error {
	if err := os.MkdirAll(varDir, 0755); err != nil {
		return err
	}
	if err := loadConfig(); err != nil {
		return err
	}
	log.Printf("Transmissionist %s starting", version)
	importSettings()
	loadRuns()
	writeCGIKey()
	writeNotifyKey()
	if inSetup() {
		log.Printf("no sign-in yet: open http://<this NAS>:%d/transmissionist/ from your home network; setup code %s", currentConfig().Port, setupCode())
	}
	installBundledWebUI()

	stop := make(chan struct{})
	go gw.run(stop)
	go keepWebUI(stop)
	go watchDownloads(stop)
	go watchPublicIP(stop)
	go watchDisk(stop)
	go sendHandedOver(stop)
	go func() {
		// Settings handed over by the root task while running.
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Minute):
			}
			importSettings()
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	close(stop)
	log.Printf("stopping")
	time.Sleep(200 * time.Millisecond)
	return nil
}

// installBundledWebUI: the package carries the web UI release it was built
// with, so the page works from the first start even without internet.
func installBundledWebUI() {
	if _, err := os.Stat(filepath.Join(webuiDir(), "index.html")); err == nil {
		return
	}
	b, err := os.ReadFile(filepath.Join(targetDir, "share", "webui.tar.gz"))
	if err != nil {
		return
	}
	if err := installWebUI(b); err != nil {
		log.Printf("bundled web UI: %v", err)
		return
	}
	log.Printf("web UI %s installed from the package", installedWebUI())
}

// ---- Settings from the old run.sh, or from the install wizard -----------------

// rootDir: where the root task leaves things for the package (owned by
// root, readable by the package's group): the certificates for HTTPS, and
// the settings of the old proxy.py it stopped.
var rootDir = envOr("TRANSMISSIONIST_ROOTDIR", "/usr/local/etc/transmissionist")

// importSettings fills in what isn't set yet: from var/import.env (the
// install wizard; deleted once read) and from the old proxy.py's settings,
// which the root task read from the running process (taken once).
func importSettings() {
	type source struct {
		path      string
		fromProxy bool
	}
	for _, src := range []source{{filepath.Join(varDir, "import.env"), false}, {filepath.Join(rootDir, "import.env"), true}} {
		raw, err := os.ReadFile(src.path)
		if err != nil || len(raw) == 0 {
			continue
		}
		sum := mac("import", string(raw))
		if src.fromProxy && currentConfig().ImportedHash == sum {
			continue // already taken
		}
		vals, err := readEnvAssignments(src.path)
		if err != nil {
			continue
		}
		var did []string
		old := currentConfig()
		c, err := updateConfig(func(c *Config) error {
			first := c.LoginHash == ""
			if v := vals["LOGIN_USER"]; validUserName(v) && first {
				if pw := vals["LOGIN_PASSWORD"]; pw != "" {
					h, err := hashPassword(pw)
					if err != nil {
						return err
					}
					c.LoginUser, c.LoginHash = v, h
					did = append(did, "sign-in")
				}
			}
			if v := vals["TRANSMISSION_USER"]; v != "" && c.TransmissionUser == "" && c.TransmissionPassword == "" {
				c.TransmissionUser = v
				c.TransmissionPassword = vals["TRANSMISSION_PASSWORD"]
				did = append(did, "Transmission login")
			}
			if src.fromProxy {
				c.ImportedHash = sum
				// Addresses and the port only on the first hand-over: once a
				// sign-in exists, nothing handed over may send the saved
				// logins somewhere else.
				if first {
					if v := vals["LOGIN_SECRET"]; len(v) >= 32 {
						c.Secret = v // sessions signed in through the old page stay signed in
					}
					if v := vals["TRANSMISSION_URL"]; strings.HasPrefix(v, "http") {
						c.TransmissionURL = v
					}
					if v := vals["VPN_URL"]; strings.HasPrefix(v, "http") {
						c.VPNURL = v
					}
					if v, err := strconv.Atoi(vals["LOGIN_PORT"]); err == nil && v >= 1024 && v < 65536 {
						c.Port = v
					}
				}
				if f := vals["IMPORTED_FROM"]; f != "" {
					c.ImportedFrom = f
				} else {
					c.ImportedFrom = "the old proxy.py"
				}
			}
			return nil
		})
		if err != nil {
			log.Printf("settings from %s: %v", src.path, err)
			continue
		}
		if !src.fromProxy {
			os.Remove(src.path) // it held passwords: not kept once read
		}
		if len(did) > 0 {
			log.Printf("settings taken from %s: %s", src.path, strings.Join(did, ", "))
		}
		if c.Port != old.Port {
			portChanged.Fire()
		}
	}
}

// readEnvAssignments reads NAME=value words from a shell script line or an
// env file, with the shell's quoting ('...', "...", backslash).
func readEnvAssignments(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 256*1024))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words, err := shellWords(line)
		if err != nil {
			continue
		}
		for _, w := range words {
			w = strings.TrimPrefix(w, "export ")
			i := strings.Index(w, "=")
			if i <= 0 {
				continue
			}
			k := w[:i]
			if !isEnvName(k) {
				continue
			}
			out[k] = w[i+1:]
		}
	}
	return out, nil
}

func isEnvName(s string) bool {
	for i, r := range s {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return s != ""
}

func shellWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("unclosed quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			i += j + 1
			inWord = true
		case c == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				cur.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, errors.New("unclosed quote")
			}
			inWord = true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			inWord = true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case c == ';' || c == '&' || c == '|' || c == '>' || c == '<':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}
