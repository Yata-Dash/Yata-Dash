//go:build !windows

package config

import (
	"os"
	"path/filepath"
)

// replaceFile renames from over to and syncs their folder, where the rename is
// recorded. A folder that can't be synced (some network shares refuse) is not
// an error: the file is already replaced.
func replaceFile(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(to)); err == nil {
		_ = syncFile(dir)
		dir.Close()
	}
	return nil
}
