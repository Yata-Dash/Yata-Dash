// Package safetycopy keeps a copy of the user's data from before an update.
//
// Opening config.json and the database converts both to the running version's
// layout. So the first start of a newer version copies them first, and going
// back to the older version is putting the two files back beside it
// (docs/SETUP.md, "Going back").
package safetycopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/fsperm"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// folderRe matches only this package's own folders: anything else in the
// backup folder is the user's, and stays.
var folderRe = regexp.MustCompile(`^before-Beta-\d{8}[a-z]?(\.partial)?$`)

// Take copies the config and the database into backups/before-<version> when
// version is newer than the one that last ran on them, and returns the folder.
// It returns "" when there is nothing to copy: a new install, the same version
// again, or an older one. Call it before either file is opened. The copy
// replaces the one from an earlier update, once it is complete.
func Take(configPath, dataPath, version string) (string, error) {
	last, err := store.LastVersion(dataPath)
	if err != nil {
		return "", err
	}
	if last >= version {
		return "", nil
	}
	hasConfig, err := exists(configPath)
	if err != nil {
		return "", err
	}
	hasData, err := exists(dataPath)
	if err != nil {
		return "", err
	}
	if !hasConfig && !hasData {
		return "", nil
	}

	backups := config.BackupDirFor(configPath)
	if err := fsperm.Dir(backups); err != nil {
		return "", err
	}
	folder := filepath.Join(backups, "before-"+version)
	partial := folder + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return "", err
	}
	defer os.RemoveAll(partial) // gone already once renamed
	if err := fsperm.Dir(partial); err != nil {
		return "", err
	}
	if hasConfig {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(partial, filepath.Base(configPath)), raw, fsperm.FileMode); err != nil {
			return "", err
		}
	}
	if hasData {
		if err := store.Snapshot(dataPath, filepath.Join(partial, filepath.Base(dataPath))); err != nil {
			return "", err
		}
	}
	if err := os.RemoveAll(folder); err != nil {
		return "", err
	}
	if err := os.Rename(partial, folder); err != nil {
		return "", err
	}
	return folder, removeOlder(backups, filepath.Base(folder))
}

// removeOlder deletes the copies earlier updates left.
func removeOlder(backups, keep string) error {
	entries, err := os.ReadDir(backups)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keep || !folderRe.MatchString(e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(backups, e.Name())); err != nil {
			return fmt.Errorf("remove the copy from an earlier update: %w", err)
		}
	}
	return nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
