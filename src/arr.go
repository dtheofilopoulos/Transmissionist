package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// Adding the subtitle script to Radarr and Sonarr (Settings → Connect →
// Custom Script), through their API. An entry that runs the old
// tag_subs.py is switched over to this script instead of adding a second.

const hookName = "Transmissionist subtitles"

func hookScriptPath() string { return filepath.Join(targetDir, "bin", "transmissionist-subs") }

type arrNotification map[string]any

func arrDo(conn ArrConn, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(conn.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", conn.Key)
	req.Header.Set("Content-Type", "application/json")
	cl := &http.Client{Timeout: 60 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach it at %s", conn.URL)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == 401:
		return errors.New("the API key was refused")
	case resp.StatusCode >= 300:
		msg := strings.TrimSpace(string(b))
		var arr []map[string]any
		if json.Unmarshal(b, &arr) == nil && len(arr) > 0 {
			if m, ok := arr[0]["errorMessage"].(string); ok {
				msg = m
			}
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func fieldValue(n arrNotification, name string) string {
	fs, _ := n["fields"].([]any)
	for _, f := range fs {
		m, _ := f.(map[string]any)
		if m["name"] == name {
			s, _ := m["value"].(string)
			return s
		}
	}
	return ""
}

func setField(n arrNotification, name, value string) {
	fs, _ := n["fields"].([]any)
	for _, f := range fs {
		m, _ := f.(map[string]any)
		if m["name"] == name {
			m["value"] = value
			return
		}
	}
	n["fields"] = append(fs, map[string]any{"name": name, "value": value})
}

// connectArr makes sure the app runs the subtitle script on import and
// upgrade. It says what it did.
func connectArr(kind string, conn ArrConn) (string, error) {
	if conn.URL == "" || conn.Key == "" {
		return "", errors.New("enter the address and the API key")
	}
	var list []arrNotification
	if err := arrDo(conn, "GET", "/api/v3/notification", nil, &list); err != nil {
		return "", err
	}
	script := hookScriptPath()
	var ours, old arrNotification
	for _, n := range list {
		if n["implementation"] != "CustomScript" {
			continue
		}
		p := fieldValue(n, "path")
		switch {
		case p == script:
			ours = n
		case strings.Contains(p, "tag_subs"):
			old = n
		}
	}
	events := func(n arrNotification) {
		n["onDownload"] = true
		n["onUpgrade"] = true
	}
	switch {
	case ours != nil:
		events(ours)
		id := fmt.Sprint(ours["id"])
		if err := arrDo(conn, "PUT", "/api/v3/notification/"+id, ours, nil); err != nil {
			return "", err
		}
		if old != nil {
			arrDo(conn, "DELETE", "/api/v3/notification/"+fmt.Sprint(old["id"]), nil, nil)
			return "Already set up; the old tag_subs.py entry was removed.", nil
		}
		return "Already set up.", nil
	case old != nil:
		setField(old, "path", script)
		setField(old, "arguments", "")
		old["name"] = hookName
		events(old)
		if err := arrDo(conn, "PUT", "/api/v3/notification/"+fmt.Sprint(old["id"]), old, nil); err != nil {
			return "", err
		}
		return "The tag_subs.py entry now runs Transmissionist instead.", nil
	}
	n := arrNotification{
		"name":           hookName,
		"implementation": "CustomScript",
		"configContract": "CustomScriptSettings",
		"onDownload":     true,
		"onUpgrade":      true,
		"tags":           []any{},
		"fields": []any{
			map[string]any{"name": "path", "value": script},
			map[string]any{"name": "arguments", "value": ""},
		},
	}
	if err := arrDo(conn, "POST", "/api/v3/notification", n, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("Added to %s (Settings → Connect).", kind), nil
}
