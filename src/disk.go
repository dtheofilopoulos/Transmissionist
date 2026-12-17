package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The download folder's free space, noted every hour for two weeks, so the
// web UI can say how long it lasts at the rate downloads have been filling
// it ("full in about 9 days"). Only what was used counts: space freed by
// deleting files doesn't make the forecast rosier.

type diskSample struct {
	T    int64 `json:"t"`    // Unix seconds
	Free int64 `json:"free"` // bytes
}

func diskPath() string { return filepath.Join(varDir, "disk.json") }

var disk struct {
	sync.Mutex
	samples []diskSample
	loaded  bool
}

func loadDisk() {
	if disk.loaded {
		return
	}
	disk.loaded = true
	if b, err := os.ReadFile(diskPath()); err == nil {
		_ = json.Unmarshal(b, &disk.samples)
	}
}

func freeSpace() (int64, error) {
	raw, err := trCall("session-get", map[string]any{"fields": []string{"download-dir"}})
	if err != nil {
		return 0, err
	}
	var s struct {
		Dir string `json:"download-dir"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, err
	}
	raw, err = trCall("free-space", map[string]any{"path": s.Dir})
	if err != nil {
		return 0, err
	}
	var f struct {
		Size int64 `json:"size-bytes"`
	}
	err = json.Unmarshal(raw, &f)
	return f.Size, err
}

func sampleDisk(now time.Time) {
	free, err := freeSpace()
	if err != nil || free < 0 {
		return
	}
	disk.Lock()
	defer disk.Unlock()
	loadDisk()
	disk.samples = append(disk.samples, diskSample{now.Unix(), free})
	cut := now.Add(-14 * 24 * time.Hour).Unix()
	i := 0
	for i < len(disk.samples) && disk.samples[i].T < cut {
		i++
	}
	disk.samples = disk.samples[i:]
	b, _ := json.Marshal(disk.samples)
	_ = writeFileAtomic(diskPath(), b, 0644)
}

func watchDisk(stop <-chan struct{}) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	select { // a little after start, when Transmission is up
	case <-stop:
		return
	case <-time.After(2 * time.Minute):
	}
	for {
		sampleDisk(time.Now())
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// diskForecast: bytes used per day over the last week (drops only), and
// the days until full at that rate. -1: not enough to tell yet (a day).
func diskForecast(samples []diskSample, now time.Time) (perDay float64, daysLeft float64) {
	from := now.Add(-7 * 24 * time.Hour).Unix()
	var used int64
	var first, last int64
	for i := 1; i < len(samples); i++ {
		a, b := samples[i-1], samples[i]
		if b.T < from {
			continue
		}
		if first == 0 {
			first = a.T
		}
		last = b.T
		if d := a.Free - b.Free; d > 0 {
			used += d
		}
	}
	span := float64(last-first) / 86400
	if span < 1 {
		return 0, -1
	}
	perDay = float64(used) / span
	if perDay <= 0 {
		return 0, -1
	}
	return perDay, float64(samples[len(samples)-1].Free) / perDay
}

func diskAPI(w http.ResponseWriter, r *http.Request) {
	disk.Lock()
	loadDisk()
	s := append([]diskSample(nil), disk.samples...)
	disk.Unlock()
	perDay, days := diskForecast(s, time.Now())
	out := map[string]any{"perDay": perDay, "daysLeft": days}
	if len(s) > 0 {
		out["free"] = s[len(s)-1].Free
	}
	writeJSON(w, 200, out)
}
