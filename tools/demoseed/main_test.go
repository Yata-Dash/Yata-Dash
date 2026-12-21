package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFailedRunCanBeRerun: a run with no platform types fails before writing
// anything, one that fails part-way leaves a folder marked as demoseed's, and
// the corrected rerun replaces it. A folder demoseed didn't write is left alone.
func TestFailedRunCanBeRerun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "defs")
	if err := writeDefs(dir, t.TempDir()); err == nil {
		t.Fatal("no platform types: want an error")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the run with no types wrote %s all the same", dir)
	}

	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, "unit3d.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeDefs(dir, broken); err == nil {
		t.Fatal("a type that doesn't load: want an error")
	}
	if err := writeDefs(dir, "../../defs/types"); err != nil {
		t.Fatalf("rerun after a failed run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "types", "unit3d.json")); err != nil {
		t.Errorf("the rerun didn't write the types: %v", err)
	}

	mine := t.TempDir()
	keep := filepath.Join(mine, "notes.txt")
	if err := os.WriteFile(keep, []byte("alice"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeDefs(mine, "../../defs/types"); err == nil {
		t.Error("a folder demoseed didn't write: want an error")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("the folder demoseed didn't write was changed: %v", err)
	}
}
