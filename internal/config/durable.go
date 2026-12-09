package config

import (
	"os"
	"path/filepath"
)

// syncFile is (*os.File).Sync, replaced by tests to watch or fail it.
var syncFile = (*os.File).Sync

// writeDurable replaces path with data, all or nothing, and has it on disk
// when it returns: without that a power cut could bring the old file back, or
// on some filesystems leave an empty one. Removing a tracker relies on it
// (see store.RemoveTracker).
func writeDurable(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = syncFile(tmp)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = replaceFile(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name()) // it holds every key
	}
	return err
}
