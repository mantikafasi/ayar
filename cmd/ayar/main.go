// Command ayar is the settings dashboard server and CLI.
//
//	ayar serve [-config ayar.toml]
//	ayar admin create <username>
//	ayar admin passwd <username>
//	ayar get [key]          (uses AYAR_URL and AYAR_KEY)
//	ayar set <key> <value>  (uses AYAR_URL and AYAR_KEY)
//	ayar healthcheck
//	ayar keygen
//	ayar backup [-force] <file>
//	ayar restore <file>
//	ayar version
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/mantikafasi/ayar/internal/backup"
	"github.com/mantikafasi/ayar/internal/config"
	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/internal/web"
	webdist "github.com/mantikafasi/ayar/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `ayar: settings dashboard

Usage:
  ayar serve [-config ayar.toml]  run the server
  ayar admin create <username>    make a dashboard login (asks for a password)
  ayar admin passwd <username>    change a password
  ayar get [key]                  print an app's settings (needs AYAR_URL and AYAR_KEY)
  ayar set <key> <value>          change one setting (value is JSON, or plain text)
  ayar healthcheck                exit 0 if the local server answers /healthz (for Docker)
  ayar keygen                     print a new secret key (for AYAR_SECRET_KEY)
  ayar backup [-force] <file>     copy the database to file (safe while the server runs)
  ayar restore <file>             replace the database with a backup (server stopped;
                                  the current one is kept as ayar.db.before-restore-<time>)
  ayar version                    print the version

Config: ayar.toml in the working directory, or -config. Env vars override it:
  AYAR_LISTEN, AYAR_DATA_DIR, AYAR_PUBLIC_URL, AYAR_HISTORY_DAYS, AYAR_METRICS_DAYS,
  AYAR_TRUST_PROXY, AYAR_SECURE_COOKIE, AYAR_SECRET_KEY, AYAR_SECRET_KEY_FILE,
  AYAR_BACKUP_EVERY, AYAR_BACKUP_KEEP

Secret settings are encrypted with AYAR_SECRET_KEY, else the key in
AYAR_SECRET_KEY_FILE, else <data_dir>/secret.key (made on first start). Backups
don't contain the key: keep a copy of it separately.
Scheduled backups: backup_every (like 24h) writes <data_dir>/backups/ayar-*.db,
keeping the newest backup_keep (default 7).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "admin":
		err = admin(os.Args[2:])
	case "get":
		err = get(os.Args[2:])
	case "set":
		err = set(os.Args[2:])
	case "healthcheck":
		err = healthcheck(os.Args[2:])
	case "keygen":
		err = keygen(os.Args[2:])
	case "backup":
		err = backupCmd(os.Args[2:])
	case "restore":
		err = restoreCmd(os.Args[2:])
	case "version", "-version", "--version":
		fmt.Println("ayar", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ayar:", err)
		os.Exit(1)
	}
}

func loadConfig(args []string, name string) (config.Config, []string, error) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	path := fs.String("config", "ayar.toml", "config file")
	fs.Parse(args)
	c, err := config.Load(*path)
	return c, fs.Args(), err
}

func openStore(c config.Config) (*store.Store, error) {
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return nil, err
	}
	return store.Open(filepath.Join(c.DataDir, "ayar.db"))
}

// healthcheck asks the server on the configured listen address for /healthz.
func healthcheck(args []string) error {
	c, _, err := loadConfig(args, "healthcheck")
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: %s", resp.Status)
	}
	return nil
}

func serve(args []string) error {
	c, _, err := loadConfig(args, "serve")
	if err != nil {
		return err
	}
	lk, err := lockDataDir(c)
	if err != nil {
		return err
	}
	defer lk.Release()
	st, err := openStore(c)
	if err != nil {
		return err
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := prepareStore(c, st, log); err != nil {
		return err
	}
	if n, _ := st.CountUsers(); n == 0 {
		log.Warn("no dashboard users yet: run `ayar admin create <username>`")
	}
	svc := core.New(st)
	srv := &web.Server{Svc: svc, Static: webdist.Dist(), PublicURL: c.PublicURL, TrustProxy: c.TrustProxy,
		SecureCookie: c.SecureCookie, Log: log, MetricsDays: c.MetricsDays}
	hs := &http.Server{Addr: c.Listen, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go backup.Run(ctx, st, filepath.Join(c.DataDir, backup.Dir), c.BackupEvery, c.BackupKeep, log)
	go svc.RunAlerts(ctx, core.DefaultAlertEvery)
	go func() { // history and metrics retention
		prune := func() {
			if n, err := st.Prune(time.Now().AddDate(0, 0, -c.HistoryDays)); err == nil && n > 0 {
				log.Info("pruned history", "rows", n)
			}
			if n, err := st.PruneMetrics(time.Now().AddDate(0, 0, -c.MetricsDays)); err == nil && n > 0 {
				log.Info("pruned metrics", "rows", n)
			}
		}
		prune()
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				prune()
			}
		}
	}()
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("ayar listening", "addr", c.Listen, "data", c.DataDir)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return hs.Shutdown(sctx)
}

func readPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func admin(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: ayar admin create|passwd <username>")
	}
	cmd := args[0]
	c, rest, err := loadConfig(args[1:], "admin")
	if err != nil {
		return err
	}
	if len(rest) != 1 || (cmd != "create" && cmd != "passwd") {
		return errors.New("usage: ayar admin create|passwd <username>")
	}
	user := rest[0]
	pw, err := readPassword("Password for " + user + ": ")
	if err != nil {
		return err
	}
	if len(pw) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		again, err := readPassword("Again: ")
		if err != nil {
			return err
		}
		if again != pw {
			return errors.New("passwords don't match")
		}
	}
	hash, err := web.HashPassword(pw)
	if err != nil {
		return err
	}
	st, err := openStore(c)
	if err != nil {
		return err
	}
	defer st.Close()
	if cmd == "create" {
		if _, err := st.UserByName(user); err == nil {
			return fmt.Errorf("user %q already exists (use `ayar admin passwd %s` to change the password)", user, user)
		}
		if _, err := st.CreateUser(user, hash, store.RoleAdmin); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		fmt.Println("created", user)
		return nil
	}
	if err := st.SetPassword(user, hash); err != nil {
		return err
	}
	fmt.Println("password changed for", user)
	return nil
}

func apiCall(method, path string, body any, out any) error {
	base := strings.TrimRight(os.Getenv("AYAR_URL"), "/")
	key := os.Getenv("AYAR_KEY")
	if base == "" || key == "" {
		return errors.New("set AYAR_URL (e.g. https://settings.example.com) and AYAR_KEY (the app's API key)")
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ayar-Actor", "cli")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, out)
}

func get(args []string) error {
	var res struct {
		Rev    int64                      `json:"rev"`
		Values map[string]json.RawMessage `json:"values"`
	}
	if err := apiCall("GET", "/v1/settings", nil, &res); err != nil {
		return err
	}
	if len(args) == 1 {
		v, ok := res.Values[args[0]]
		if !ok {
			return fmt.Errorf("no setting %q", args[0])
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			fmt.Println(s)
		} else {
			fmt.Println(string(v))
		}
		return nil
	}
	keys := make([]string, 0, len(res.Values))
	for k := range res.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("%s = %s\n", k, res.Values[k])
	}
	fmt.Printf("# rev %d\n", res.Rev)
	return nil
}

func set(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: ayar set <key> <value>")
	}
	raw := json.RawMessage(args[1])
	if !json.Valid(raw) {
		raw, _ = json.Marshal(args[1]) // plain text
	}
	var res struct {
		Rev int64 `json:"rev"`
	}
	if err := apiCall("POST", "/v1/settings", map[string]any{"values": map[string]json.RawMessage{args[0]: raw}}, &res); err != nil {
		return err
	}
	fmt.Printf("ok, rev %d\n", res.Rev)
	return nil
}
