package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDamagedConfigStartsFresh(t *testing.T) {
	setupDirs(t)
	os.WriteFile(configPath(), []byte(`{"login_user":"dio","port":`), 0600)
	if err := loadConfig(); err != nil {
		t.Fatal("didn't start:", err)
	}
	if !inSetup() {
		t.Fatal("not in setup after a damaged file")
	}
	m, _ := filepath.Glob(configPath() + ".damaged-*")
	if len(m) != 1 {
		t.Fatal("damaged file not kept aside")
	}
}
