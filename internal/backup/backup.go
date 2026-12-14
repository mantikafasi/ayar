package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/mantikafasi/ayar/internal/store"
)

// DBFile is the database file name inside the data directory.
const DBFile = "ayar.db"

// Dir is the folder for scheduled backups inside the data directory.
const Dir = "backups"

// stamp is the time format used in backup file names (UTC).
const stamp = "20060102-150405"

var scheduledName = regexp.MustCompile(`^ayar-(\d{8}-\d{6})\.db$`)

// ScheduledName is the file name of a scheduled backup made at t.
func ScheduledName(t time.Time) string { return "ayar-" + t.UTC().Format(stamp) + ".db" }

// DownloadName is the file name offered for a backup downloaded at t.
func DownloadName(t time.Time) string { return "ayar-backup-" + t.UTC().Format(stamp) + ".db" }

// ErrLocked means another process (a running server) holds the data
// directory lock.
var ErrLocked = errors.New("the data directory is in use by a running ayar server")

// Lock is an exclusive lock on a data directory. `ayar serve` holds it for its
// whole run and `ayar restore` takes it, so a restore can't swap the database
// under a live server and a server can't start mid-restore.
type Lock struct{ f *os.File }

// TryLock takes the lock file <dataDir>/ayar.lock without waiting. It returns
// ErrLocked when another process holds it.
func TryLock(dataDir string) (*Lock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, "ayar.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Write makes a consistent copy of the database at path. An existing file is
// replaced only with force. The copy is written next to path first and
// renamed into place, so a failed backup never leaves a partial file.
func Write(st *store.Store, path string, force bool) error {
	if _, err := os.Lstat(path); err == nil && !force {
		return fmt.Errorf("%s already exists (use -force to overwrite it)", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".ayar-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "ayar.db")
	if err := st.BackupTo(tmp); err != nil {
		return err
	}
	if err := syncFile(tmp); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Rotate deletes the oldest scheduled backups in dir so that at most keep
// remain. Only files named like ScheduledName are touched.
func Rotate(dir string, keep int) ([]string, error) {
	names, err := scheduled(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for len(names) > keep {
		p := filepath.Join(dir, names[0])
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, p)
		names = names[1:]
	}
	return removed, nil
}

// scheduled lists scheduled backup file names in dir, oldest first.
func scheduled(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.Type().IsRegular() && scheduledName.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out) // the time stamp sorts as text
	return out, nil
}

// Latest returns the time of the newest scheduled backup in dir (zero if none).
func Latest(dir string) time.Time {
	names, _ := scheduled(dir)
	if len(names) == 0 {
		return time.Time{}
	}
	m := scheduledName.FindStringSubmatch(names[len(names)-1])
	t, err := time.Parse(stamp, m[1])
	if err != nil {
		return time.Time{}
	}
	return t
}

// Scheduled writes one scheduled backup into dir and rotates old ones.
func Scheduled(st *store.Store, dir string, keep int, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, ScheduledName(now))
	if err := Write(st, path, false); err != nil {
		return "", err
	}
	_, err := Rotate(dir, keep)
	return path, err
}

// Run makes a backup into dir every interval until ctx ends, keeping the
// newest keep. The first one is due one interval after the newest backup
// already in dir, so restarts don't push backups back; with none, it runs
// at once.
func Run(ctx context.Context, st *store.Store, dir string, every time.Duration, keep int, log *slog.Logger) {
	if every <= 0 {
		return
	}
	if old, _ := filepath.Glob(filepath.Join(dir, ".ayar-backup-*")); len(old) > 0 {
		for _, p := range old { // left by a backup cut short
			os.RemoveAll(p)
		}
	}
	next := time.Now()
	if last := Latest(dir); !last.IsZero() {
		next = last.Add(every)
	}
	for {
		wait := time.Until(next)
		if wait < 0 {
			wait = 0
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		now := time.Now()
		if p, err := Scheduled(st, dir, keep, now); err != nil {
			log.Error("scheduled backup failed", "err", err)
		} else {
			log.Info("scheduled backup written", "file", p)
		}
		next = now.Add(every)
	}
}

// Restore replaces the database in dataDir with the backup at src. The server
// must be stopped: the caller holds the data directory lock (see TryLock).
// src is copied into the data directory and checked (store.CheckFile) before
// anything is moved. The current ayar.db and its -wal/-shm files are moved
// aside to ayar.db.before-restore-<time>; that name is returned ("" when there
// was no database).
func Restore(dataDir, src string, now time.Time) (string, error) {
	dst := filepath.Join(dataDir, DBFile)
	if a, err := os.Stat(src); err != nil {
		return "", err
	} else if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
		return "", errors.New("the backup is the live database file itself")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	tmp := dst + ".restoring"
	cleanTmp := func() {
		for _, sfx := range []string{"", "-wal", "-shm", "-journal"} {
			os.Remove(tmp + sfx)
		}
	}
	cleanTmp()
	defer cleanTmp()
	if err := copyFile(src, tmp); err != nil {
		return "", err
	}
	if err := store.CheckFile(tmp); err != nil {
		return "", fmt.Errorf("not restoring %s: %w", src, err)
	}
	for _, sfx := range []string{"-wal", "-shm", "-journal"} {
		os.Remove(tmp + sfx)
	}
	var aside string
	if _, err := os.Stat(dst); err == nil {
		aside = dst + ".before-restore-" + now.UTC().Format(stamp)
		if _, err := os.Stat(aside); err == nil {
			return "", fmt.Errorf("%s already exists", aside)
		}
		for _, sfx := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(dst+sfx, aside+sfx); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("moving the current database aside: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return aside, err
	}
	if d, err := os.Open(dataDir); err == nil {
		d.Sync()
		d.Close()
	}
	return aside, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
