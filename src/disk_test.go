package main

import (
	"testing"
	"time"
)

func TestDiskForecast(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var s []diskSample
	free := int64(100e9)
	for h := 72; h >= 0; h-- { // three days, 1 GB used an hour, a cleanup in the middle
		s = append(s, diskSample{now.Add(-time.Duration(h) * time.Hour).Unix(), free})
		free -= 1e9
		if h == 36 {
			free += 30e9
		}
	}
	perDay, days := diskForecast(s, now)
	if perDay < 23.5e9 || perDay > 24.5e9 {
		t.Fatalf("per day: %v", perDay)
	}
	if days < 2 || days > 3 {
		t.Fatalf("days left: %v", days)
	}
	if _, d := diskForecast(s[len(s)-5:], now); d != -1 {
		t.Fatal("a few hours aren't enough to tell")
	}
}
