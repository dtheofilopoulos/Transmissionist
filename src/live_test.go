package main

import (
	"encoding/json"
	"testing"
)

func TestLiveFields(t *testing.T) {
	f, ok := liveFields("name,percentDone,id,labels")
	if !ok || f[0] != "id" || len(f) != 4 {
		t.Fatalf("got %v %v", f, ok)
	}
	if _, ok := liveFields("name,x;rm"); ok {
		t.Fatal("odd field accepted")
	}
	if _, ok := liveFields(""); ok {
		t.Fatal("no fields accepted")
	}
}

func TestMergeChanges(t *testing.T) {
	a := []byte(`{"torrents":[{"id":1,"p":0.1},{"id":2,"p":0.5}],"removed":[]}`)
	b := []byte(`{"torrents":[{"id":1,"p":0.2}],"removed":[2]}`)
	var out liveChanges
	if err := json.Unmarshal(mergeChanges(a, b), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Torrents) != 1 || string(out.Torrents[0]) != `{"id":1,"p":0.2}` || len(out.Removed) != 1 || out.Removed[0] != 2 {
		t.Fatalf("got %+v", out)
	}
}
