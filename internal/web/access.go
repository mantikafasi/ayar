package web

import (
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/proto"
	"github.com/mantikafasi/ayar/skills"
)

// level is the user's access on an app; admins manage everything.
func (s *Server) level(u *store.User, slug string) string {
	if u.IsAdmin() {
		return store.LevelManage
	}
	l, err := s.Svc.Store.Access(u.ID, slug)
	if err != nil {
		return store.LevelNone
	}
	return l
}

// need wraps an app route so it runs only with at least the given level.
// Users without any access get 404, so app ids don't leak.
func (s *Server) need(min string, h uiHandler) uiHandler {
	return func(w http.ResponseWriter, r *http.Request, u uiCtx) {
		have := s.level(u.user, r.PathValue("slug"))
		if have == store.LevelNone {
			jsonErr(w, http.StatusNotFound, "not found")
			return
		}
		if store.LevelRank(have) < store.LevelRank(min) {
			jsonErr(w, http.StatusForbidden, "you need "+min+" access to this app")
			return
		}
		h(w, r, u)
	}
}

func adminOnly(h uiHandler) uiHandler {
	return func(w http.ResponseWriter, r *http.Request, u uiCtx) {
		if !u.user.IsAdmin() {
			jsonErr(w, http.StatusForbidden, "only admins can do this")
			return
		}
		h(w, r, u)
	}
}

type userView struct {
	*store.User
	Access   map[string]string `json:"access"`
	Passkeys int               `json:"passkeys"`
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	us, err := s.Svc.Store.ListUsers()
	if err != nil {
		saveErr(w, err)
		return
	}
	pk, _ := s.Svc.Store.CountPasskeys()
	out := []userView{}
	for _, u := range us {
		acc, err := s.Svc.Store.AccessMap(u.ID)
		if err != nil {
			saveErr(w, err)
			return
		}
		out = append(out, userView{User: u, Access: acc, Passkeys: pk[u.ID]})
	}
	writeJSON(w, http.StatusOK, out)
}

func validRole(r string) bool { return r == store.RoleAdmin || r == store.RoleUser }

func validUsername(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, c := range n {
		if c <= ' ' || c == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	var req struct {
		Username string            `json:"username"`
		Password string            `json:"password"`
		Role     string            `json:"role"`
		Access   map[string]string `json:"access"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) {
		jsonErr(w, http.StatusBadRequest, "username must be 1-64 characters without spaces")
		return
	}
	if req.Role == "" {
		req.Role = store.RoleUser
	}
	if !validRole(req.Role) {
		jsonErr(w, http.StatusBadRequest, "role must be admin or user")
		return
	}
	if len(req.Password) < 8 {
		jsonErr(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	if _, err := s.Svc.Store.UserByName(req.Username); err == nil {
		jsonErr(w, http.StatusConflict, "a user with this name already exists")
		return
	}
	for app, lvl := range req.Access {
		if !s.checkAccessEntry(w, app, lvl) {
			return
		}
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		saveErr(w, err)
		return
	}
	id, err := s.Svc.Store.CreateUser(req.Username, hash, req.Role)
	if err != nil {
		saveErr(w, err)
		return
	}
	for app, lvl := range req.Access {
		s.Svc.Store.SetAccess(id, app, lvl)
	}
	s.Svc.Emit(core.Event{Type: "users"})
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) checkAccessEntry(w http.ResponseWriter, app, lvl string) bool {
	if lvl != store.LevelNone && store.LevelRank(lvl) == 0 {
		jsonErr(w, http.StatusBadRequest, "access level must be view, edit, manage or empty")
		return false
	}
	if _, err := s.Svc.Store.GetApp(app); err != nil {
		jsonErr(w, http.StatusBadRequest, "unknown app "+app)
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return 0, false
	}
	return id, true
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, u uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	target, err := s.Svc.Store.UserByID(id)
	if err != nil {
		saveErr(w, err)
		return
	}
	var req struct {
		Role     *string `json:"role"`
		Password *string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Role != nil && *req.Role != target.Role {
		if !validRole(*req.Role) {
			jsonErr(w, http.StatusBadRequest, "role must be admin or user")
			return
		}
		if target.IsAdmin() && !s.otherAdmins() {
			jsonErr(w, http.StatusConflict, "this is the last admin; make someone else admin first")
			return
		}
		if err := s.Svc.Store.SetRole(id, *req.Role); err != nil {
			saveErr(w, err)
			return
		}
	}
	if req.Password != nil {
		if len(*req.Password) < 8 {
			jsonErr(w, http.StatusBadRequest, "password must be at least 8 characters")
			return
		}
		hash, err := HashPassword(*req.Password)
		if err != nil {
			saveErr(w, err)
			return
		}
		if err := s.Svc.Store.SetPassword(target.Username, hash); err != nil {
			saveErr(w, err)
			return
		}
	}
	s.Svc.Emit(core.Event{Type: "users"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// otherAdmins reports whether more than one admin exists.
func (s *Server) otherAdmins() bool {
	n, err := s.Svc.Store.CountAdmins()
	return err == nil && n > 1
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, u uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if id == u.user.ID {
		jsonErr(w, http.StatusConflict, "you can't delete yourself")
		return
	}
	target, err := s.Svc.Store.UserByID(id)
	if err != nil {
		saveErr(w, err)
		return
	}
	if target.IsAdmin() && !s.otherAdmins() {
		jsonErr(w, http.StatusConflict, "this is the last admin")
		return
	}
	if err := s.Svc.Store.DeleteUser(id); err != nil {
		saveErr(w, err)
		return
	}
	s.Svc.Emit(core.Event{Type: "users"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// setAccess replaces a user's per-app levels with the given map.
func (s *Server) setAccess(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.Svc.Store.UserByID(id); err != nil {
		saveErr(w, err)
		return
	}
	var req map[string]string
	if !readJSON(w, r, &req) {
		return
	}
	for app, lvl := range req {
		if !s.checkAccessEntry(w, app, lvl) {
			return
		}
	}
	cur, err := s.Svc.Store.AccessMap(id)
	if err != nil {
		saveErr(w, err)
		return
	}
	for app := range cur {
		if _, keep := req[app]; !keep {
			s.Svc.Store.SetAccess(id, app, store.LevelNone)
		}
	}
	for app, lvl := range req {
		if err := s.Svc.Store.SetAccess(id, app, lvl); err != nil {
			saveErr(w, err)
			return
		}
	}
	s.Svc.Emit(core.Event{Type: "users"})
	s.Svc.Emit(core.Event{Type: "apps"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !CheckPassword(req.Current, u.user.PassHash) {
		jsonErr(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if len(req.New) < 8 {
		jsonErr(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}
	hash, err := HashPassword(req.New)
	if err != nil {
		saveErr(w, err)
		return
	}
	// SetPassword signs out every session, so start a fresh one for this tab.
	if err := s.Svc.Store.SetPassword(u.user.Username, hash); err != nil {
		saveErr(w, err)
		return
	}
	s.startSession(w, u.user)
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, u uiCtx) {
	ts, err := s.Svc.Store.Tokens(u.user.ID)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 {
		jsonErr(w, http.StatusBadRequest, "give the token a name (up to 64 characters)")
		return
	}
	tok := "ayu_" + randomToken(32)
	id, err := s.Svc.Store.AddToken(u.user.ID, req.Name, HashKey(tok))
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "token": tok})
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request, u uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Svc.Store.DeleteToken(u.user.ID, id); err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) postMetrics(w http.ResponseWriter, r *http.Request, a *store.App) {
	var req struct {
		Points []proto.Point `json:"points"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	pts := req.Points
	if err := s.Svc.AddMetrics(a.Slug, pts); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"stored": len(pts)})
}

// metricsInfo lists an app's series and its dashboard panels.
func (s *Server) metricsInfo(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	slug := r.PathValue("slug")
	names, err := s.Svc.Store.MetricNames(slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	var panels any
	if sc, _ := s.Svc.Schema(slug); sc != nil && sc.Dashboard != nil {
		panels = sc.Dashboard.Panels
	}
	writeJSON(w, http.StatusOK, map[string]any{"series": names, "panels": panels, "retention_days": s.MetricsDays})
}

// queryMetric returns bucketed values: ?name=&agg=&range=1h (or from&to in ms) &points=120
func (s *Server) queryMetric(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	q := r.URL.Query()
	name := q.Get("name")
	agg := q.Get("agg")
	if agg == "" {
		agg = "avg"
	}
	now := time.Now().UnixMilli()
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	if to <= 0 {
		to = now
	}
	if rg := q.Get("range"); rg != "" {
		d, err := parseRange(rg)
		if err != nil {
			jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
		from = to - d.Milliseconds()
	}
	if from <= 0 || from >= to {
		from = to - time.Hour.Milliseconds()
	}
	points, _ := strconv.Atoi(q.Get("points"))
	if points <= 0 || points > 500 {
		points = 120
	}
	step := time.Duration((to-from)/int64(points)) * time.Millisecond
	if step < time.Second {
		step = time.Second
	}
	// Align to the step so buckets don't wobble between refreshes.
	from = from / step.Milliseconds() * step.Milliseconds()
	b, err := s.Svc.Store.QueryMetric(r.PathValue("slug"), name, agg, from, to+1, step)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "agg": agg, "from": from, "to": to, "step": step.Milliseconds(), "buckets": b})
}

var errBadRange = errors.New("range must look like 15m, 1h, 6h, 24h or 7d")

func parseRange(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 || n > 400 {
			return 0, errBadRange
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, errBadRange
	}
	return d, nil
}

// skill serves the agent skill: /skill.md and /skill/<reference>.md. The
// server's address replaces {{AYAR_URL}} so the examples work as pasted.
func (s *Server) skill(w http.ResponseWriter, r *http.Request) {
	name := "ayar-integrate/SKILL.md"
	if f := r.PathValue("file"); f != "" {
		if strings.ContainsAny(f, "/\\") || !strings.HasSuffix(f, ".md") {
			http.NotFound(w, r)
			return
		}
		name = "ayar-integrate/references/" + f
	}
	b, err := fs.ReadFile(skills.FS, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := s.PublicURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil || (s.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https") {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Write([]byte(strings.ReplaceAll(string(b), "{{AYAR_URL}}", base)))
}
