package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/mantikafasi/ayar/internal/backup"
	"github.com/mantikafasi/ayar/internal/config"
	"github.com/mantikafasi/ayar/internal/store"
)

// lockDataDir takes the data directory lock that `ayar restore` checks for.
func lockDataDir(c config.Config) (*backup.Lock, error) {
	lk, err := backup.TryLock(c.DataDir)
	if errors.Is(err, backup.ErrLocked) {
		return nil, fmt.Errorf("another ayar server is already running with data dir %s", c.DataDir)
	}
	return lk, err
}

// prepareStore loads the secret key, encrypts secrets still stored in plain
// text and marks action runs left over by a previous process as timed out.
func prepareStore(c config.Config, st *store.Store, log *slog.Logger) error {
	info, err := backup.SetupKey(c, st)
	if err != nil {
		return err
	}
	if info.Created {
		log.Warn("created a new secret key for encrypting secret settings: back this file up separately, "+
			"it is NOT inside database backups and without it encrypted secrets can't be read", "file", info.Source)
	}
	if n, err := backup.EncryptSecrets(st); err != nil {
		return fmt.Errorf("encrypting stored secrets: %w", err)
	} else if n > 0 {
		log.Info("encrypted secret values that were stored in plain text", "values", n)
	}
	return st.FailStaleRuns()
}

func keygen(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: ayar keygen")
	}
	fmt.Println(store.NewKey())
	return nil
}

// flagsAnywhere parses flags given before or after the positional arguments.
func flagsAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func backupCmd(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	path := fs.String("config", "ayar.toml", "config file")
	force := fs.Bool("force", false, "overwrite an existing file")
	rest, err := flagsAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: ayar backup [-force] <file>")
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	db := filepath.Join(c.DataDir, backup.DBFile)
	if _, err := os.Stat(db); err != nil {
		return fmt.Errorf("no database to back up: %w", err)
	}
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := backup.Write(st, rest[0], *force); err != nil {
		return err
	}
	fmt.Println("backup written to", rest[0])
	fmt.Println("note: the secret key (AYAR_SECRET_KEY or " + filepath.Join(c.DataDir, backup.KeyFile) +
		") is not in the backup; keep a copy of it separately or encrypted secrets in this backup can't be read")
	return nil
}

// serverAnswers reports whether a server answers /healthz on the configured
// listen address.
func serverAnswers(c config.Config) bool {
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return false
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	cl := &http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// restoreCmd swaps in a backup. It only runs with the server stopped: it
// takes the data directory lock that `ayar serve` holds while it runs, and also
// refuses when something answers /healthz on the configured listen address.
func restoreCmd(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	path := fs.String("config", "ayar.toml", "config file")
	rest, err := flagsAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: ayar restore <file>   (with the server stopped)")
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	lk, err := backup.TryLock(c.DataDir)
	if errors.Is(err, backup.ErrLocked) {
		return errors.New("the ayar server is running: stop it first, then restore")
	}
	if err != nil {
		return err
	}
	defer lk.Release()
	if serverAnswers(c) {
		return fmt.Errorf("an ayar server answers on %s: stop it first, then restore", c.Listen)
	}
	aside, err := backup.Restore(c.DataDir, rest[0], time.Now())
	if err != nil {
		return err
	}
	if aside != "" {
		fmt.Println("previous database moved to", aside)
	}
	fmt.Println("restored", rest[0], "into", filepath.Join(c.DataDir, backup.DBFile))
	st, err := store.Open(filepath.Join(c.DataDir, backup.DBFile))
	if err != nil {
		return err
	}
	defer st.Close()
	if n, err := st.EncryptedCount(); err == nil && n > 0 {
		// SetupKey never creates a key while encrypted rows exist.
		if _, err := backup.SetupKey(c, st); err != nil {
			fmt.Println("warning:", err)
			fmt.Println("the server won't start until it has the secret key this backup was made with")
		}
	}
	return nil
}
