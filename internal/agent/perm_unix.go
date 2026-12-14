//go:build unix

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// checkConfigPerms refuses a config file that someone other than root or the
// agent's own user could change, directly or by replacing it in its folder.
func checkConfigPerms(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("config: %s is not a regular file", path)
	}
	if err := checkOwnedSafely(path, st, false); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	dst, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return checkOwnedSafely(dir, dst, true)
}

func checkOwnedSafely(path string, st os.FileInfo, isDir bool) error {
	mode := st.Mode()
	what := "the config file"
	if isDir {
		what = "the folder holding the config file"
	}
	// A sticky world-writable folder (like /tmp) still stops others from
	// replacing files they don't own, but a config in /tmp is a bad idea anyway.
	if mode.Perm()&0o022 != 0 {
		return fmt.Errorf("refusing to start: %s %s is writable by group or others (mode %04o). "+
			"Whoever can write it decides which commands the agent runs; fix with: chmod go-w %s",
			what, path, mode.Perm(), path)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		if uid := int(sys.Uid); uid != 0 && uid != os.Geteuid() {
			return fmt.Errorf("refusing to start: %s %s is owned by uid %d, not root or the agent's user (uid %d)",
				what, path, uid, os.Geteuid())
		}
	}
	return nil
}
