package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// atomicWrite writes data to path by first writing path+".tmp" in the same
// directory and then renaming it into place, so readers never observe a
// partially-written file. mode is applied explicitly (rather than relying on
// the umask) so callers get exactly the permission bits they asked for.
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating directory %s: %w — check filesystem permissions", dir, err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return fmt.Errorf("writing temp file %s: %w — check filesystem permissions", tmp, err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("setting permissions on %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("renaming %s to %s: %w", tmp, path, err)
	}
	return nil
}
