package store

import (
	"maps"
	"path/filepath"
	"testing"
)

func TestClientMemoryIsReplacedWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []map[string]string{{"a": "1", "b": "2"}, {"b": "3"}, {}, {"c": "4"}} {
		if err := db.SetClientMemory(want); err != nil {
			t.Fatal(err)
		}
		if got, err := db.ClientMemory(); err != nil || !maps.Equal(got, want) {
			t.Errorf("%v, %v, want %v", got, err, want)
		}
	}
	db.Close()
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, _ := db.ClientMemory(); got["c"] != "4" {
		t.Errorf("after a restart: %v", got)
	}
}
