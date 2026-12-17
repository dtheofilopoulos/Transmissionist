package main

import "testing"

func TestQCIDFromName(t *testing.T) {
	for n, want := range map[string]string{
		"jeltz.direct.quickconnect.to":              "jeltz",
		"*.jeltz.direct.quickconnect.to":            "jeltz",
		"192-168-1-10.jeltz.direct.quickconnect.to": "jeltz",
		"Jeltz.Direct.QuickConnect.to":              "jeltz",
		"jeltz.quickconnect.to":                     "",
		"jeltz.synology.me":                         "",
		"1abc.direct.quickconnect.to":               "",
		"direct.quickconnect.to":                    "",
	} {
		if got := qcIDFromName(n); got != want {
			t.Errorf("qcIDFromName(%q) = %q, want %q", n, got, want)
		}
	}
}
