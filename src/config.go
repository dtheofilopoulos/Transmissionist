package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config is everything the gateway keeps, in var/config.json (root and the
// package's own user only: it holds Transmission's password).
type Config struct {
	Port         int    `json:"port"`
	TLS          string `json:"tls"`      // "auto" (HTTPS too, when a certificate is there) or "off"
	TLSName      string `json:"tls_name"` // the certificate offered for addresses it doesn't name
	LoginUser    string `json:"login_user"`
	LoginHash    string `json:"login_hash"`
	Secret       string `json:"secret"` // signs the session cookies
	SessionHours int    `json:"session_hours"`
	// No sign-in from the home network: a browser on a private address,
	// using the NAS by IP address or local name, goes straight in.
	HomeNoLogin  bool `json:"home_no_login"`
	RememberDays int  `json:"remember_days"`

	TransmissionURL      string `json:"transmission_url"`
	TransmissionUser     string `json:"transmission_user"`
	TransmissionPassword string `json:"transmission_password"`
	VPNURL               string `json:"vpn_url"`

	// The Transmissionic web UI is served from the package's own copy, so a
	// Transmission update (which brings back its default web UI) changes
	// nothing here.
	WebUI     bool `json:"webui"`
	WebUIAuto bool `json:"webui_auto"`

	Subs SubsConfig `json:"subs"`

	// Notifications on phones and computers for downloads that finished.
	PushDownloads bool `json:"push_downloads"`

	// The key for "Send to NAS" (an iPhone Shortcut, a script): adds
	// torrents without a sign-in. Empty: off.
	SendKey string `json:"send_key,omitempty"`

	Radarr ArrConn `json:"radarr"`
	Sonarr ArrConn `json:"sonarr"`

	// Where settings were taken from on first start (the old run.sh), so the
	// settings page can say what to clean up.
	ImportedFrom string `json:"imported_from,omitempty"`
	ImportedHash string `json:"imported_hash,omitempty"`
}

type ArrConn struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

// SubsConfig is what the Radarr/Sonarr script needs. It holds no secrets: the
// script reads it from the gateway, or from a copy anyone on the NAS can read.
type SubsConfig struct {
	Enabled bool     `json:"enabled"`
	Keep    []string `json:"keep"`   // language codes to keep, e.g. ["el","en"]
	Others  string   `json:"others"` // "delete" or "tag"
	UTF8    bool     `json:"utf8"`   // rewrite kept subtitles as UTF-8
}

func defaultConfig() Config {
	return Config{
		Port:            9092,
		TLS:             "auto",
		TLSName:         "quickconnect.to",
		Secret:          randomHex(32),
		SessionHours:    12,
		HomeNoLogin:     true,
		RememberDays:    30,
		TransmissionURL: "http://127.0.0.1:9091",
		VPNURL:          "http://127.0.0.1:9095",
		WebUI:           true,
		WebUIAuto:       true,
		Subs:            SubsConfig{Enabled: true, Keep: []string{"el", "en"}, Others: "delete", UTF8: true},
		PushDownloads:   true,
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var (
	cfgMu sync.Mutex
	cfg   Config
)

func configPath() string { return filepath.Join(varDir, "config.json") }

// subsCopyPath: a copy of the subtitle settings anyone on the NAS can read,
// for the script when the gateway can't be reached.
func subsCopyPath() string { return filepath.Join(targetDir, "etc", "subs.json") }

func loadConfig() error {
	c := defaultConfig()
	b, err := os.ReadFile(configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if jerr := json.Unmarshal(b, &c); jerr != nil {
			// Damaged (a power cut while saving, say): kept aside, and
			// Transmissionist starts as new (sign-in set again from home)
			// rather than not at all.
			aside := configPath() + ".damaged-" + time.Now().Format("20060102-150405")
			_ = os.Rename(configPath(), aside)
			log.Printf("settings file damaged (%v): kept as %s; starting with new settings", jerr, filepath.Base(aside))
			c = defaultConfig()
			err = os.ErrNotExist
		}
	}
	c.normalize()
	cfgMu.Lock()
	cfg = c
	cfgMu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return saveConfig(c)
	}
	writeSubsCopy(c)
	writePortFile(c)
	return nil
}

func (c *Config) normalize() {
	d := defaultConfig()
	if c.Port <= 0 || c.Port > 65535 {
		c.Port = d.Port
	}
	if c.TLS != "off" {
		c.TLS = "auto"
	}
	if c.TLSName == "" {
		c.TLSName = d.TLSName
	}
	if len(c.Secret) < 32 {
		c.Secret = d.Secret
	}
	if c.SessionHours <= 0 {
		c.SessionHours = d.SessionHours
	}
	if c.RememberDays <= 0 {
		c.RememberDays = d.RememberDays
	}
	if c.TransmissionURL == "" {
		c.TransmissionURL = d.TransmissionURL
	}
	c.TransmissionURL = strings.TrimRight(c.TransmissionURL, "/")
	if c.VPNURL == "" {
		c.VPNURL = d.VPNURL
	}
	c.VPNURL = strings.TrimRight(c.VPNURL, "/")
	if c.Subs.Others != "tag" {
		c.Subs.Others = "delete"
	}
	if c.Subs.Keep == nil {
		c.Subs.Keep = []string{}
	}
	for i, l := range c.Subs.Keep {
		c.Subs.Keep[i] = strings.ToLower(strings.TrimSpace(l))
	}
}

func currentConfig() Config {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	c := cfg
	c.Subs.Keep = append([]string(nil), cfg.Subs.Keep...)
	return c
}

// updateConfig changes the settings under the lock and saves them.
func updateConfig(f func(*Config) error) (Config, error) {
	cfgMu.Lock()
	c := cfg
	c.Subs.Keep = append([]string(nil), cfg.Subs.Keep...)
	if err := f(&c); err != nil {
		cfgMu.Unlock()
		return c, err
	}
	c.normalize()
	cfg = c
	cfgMu.Unlock()
	return c, saveConfig(c)
}

func saveConfig(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(configPath(), b, 0600); err != nil {
		return err
	}
	writeSubsCopy(c)
	writePortFile(c)
	return nil
}

// hookConfig is what the subtitle script reads: the subtitle settings and
// where to report what it did.
type hookConfig struct {
	SubsConfig
	Port int `json:"port"`
}

// writePortFile tells the DSM menu entry which port to open.
func writePortFile(c Config) {
	p := filepath.Join(targetDir, "ui", "port.txt")
	if _, err := os.Stat(filepath.Dir(p)); err != nil {
		return
	}
	writeFileAtomic(p, []byte(strconv.Itoa(c.Port)+"\n"), 0644)
}

func writeSubsCopy(c Config) {
	b, _ := json.MarshalIndent(hookConfig{c.Subs, c.Port}, "", "  ")
	p := subsCopyPath()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return
	}
	if err := writeFileAtomic(p, b, 0644); err != nil {
		log.Printf("subtitle settings copy: %v", err)
	}
}

func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil { // on disk before it takes the old one's place
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}
