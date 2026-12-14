package web

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mantikafasi/ayar/internal/backup"
)

// downloadBackup streams a consistent copy of the database (VACUUM INTO a
// temporary file next to the database, removed afterwards). The secret key
// is not in it.
func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request, u uiCtx) {
	db, err := s.Svc.Store.Path()
	if err != nil || db == "" {
		jsonErr(w, http.StatusInternalServerError, "can't find the database file")
		return
	}
	dir, err := os.MkdirTemp(filepath.Dir(db), ".ayar-download-")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "backup: "+err.Error())
		return
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "ayar.db")
	if err := s.Svc.Store.BackupTo(tmp); err != nil {
		s.Log.Error("backup download", "err", err)
		jsonErr(w, http.StatusInternalServerError, "backup failed")
		return
	}
	f, err := os.Open(tmp)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "backup: "+err.Error())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "backup: "+err.Error())
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+backup.DownloadName(time.Now())+`"`)
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		s.Log.Warn("backup download cut short", "user", u.user.Username, "err", err)
		return
	}
	s.Log.Info("backup downloaded", "user", u.user.Username, "bytes", st.Size())
}
