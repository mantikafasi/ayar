// Package web serves the JSON API, the SSE stream and the WebSocket endpoint,
// plus the embedded Svelte dashboard.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
)

const (
	sessionCookie = "ayar_session"
	sessionTTL    = 30 * 24 * time.Hour
	maxBody       = 1 << 20
)

// Server is the HTTP side of ayar.
type Server struct {
	Svc          *core.Service
	Static       fs.FS // built dashboard (web/dist); may be nil
	PublicURL    string
	TrustProxy   bool
	SecureCookie bool
	Log          *slog.Logger
	MetricsDays  int // how long metric samples are kept (shown on the Stats tab)

	loginLimit *limiter
	ceremonies *ceremonies
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	s.loginLimit = newLimiter(10, 10*time.Minute)
	s.ceremonies = newCeremonies()
	mux := http.NewServeMux()

	// Browser API (session cookie + CSRF header on writes).
	mux.HandleFunc("POST /ui/api/login", s.login)
	mux.HandleFunc("POST /ui/api/passkey/begin", s.passkeyLoginBegin)
	mux.HandleFunc("POST /ui/api/passkey/finish", s.passkeyLoginFinish)
	mux.HandleFunc("POST /ui/api/logout", s.ui(s.logout))
	mux.HandleFunc("GET /ui/api/me", s.ui(s.me))
	mux.HandleFunc("POST /ui/api/me/password", s.ui(browserOnly(s.changePassword)))
	mux.HandleFunc("GET /ui/api/me/tokens", s.ui(browserOnly(s.listTokens)))
	mux.HandleFunc("POST /ui/api/me/tokens", s.ui(browserOnly(s.createToken)))
	mux.HandleFunc("DELETE /ui/api/me/tokens/{id}", s.ui(browserOnly(s.deleteToken)))
	mux.HandleFunc("GET /ui/api/me/passkeys", s.ui(browserOnly(s.listPasskeys)))
	mux.HandleFunc("POST /ui/api/me/passkeys/begin", s.ui(browserOnly(s.passkeyAddBegin)))
	mux.HandleFunc("POST /ui/api/me/passkeys/finish", s.ui(browserOnly(s.passkeyAddFinish)))
	mux.HandleFunc("DELETE /ui/api/me/passkeys/{id}", s.ui(browserOnly(s.deletePasskey)))

	mux.HandleFunc("GET /ui/api/users", s.ui(adminOnly(s.listUsers)))
	mux.HandleFunc("POST /ui/api/users", s.ui(adminOnly(s.createUser)))
	mux.HandleFunc("PATCH /ui/api/users/{id}", s.ui(adminOnly(s.updateUser)))
	mux.HandleFunc("DELETE /ui/api/users/{id}", s.ui(adminOnly(s.deleteUser)))
	mux.HandleFunc("PUT /ui/api/users/{id}/access", s.ui(adminOnly(s.setAccess)))
	mux.HandleFunc("GET /ui/api/admin/backup", s.ui(adminOnly(s.downloadBackup)))

	mux.HandleFunc("GET /ui/api/apps", s.ui(s.listApps))
	mux.HandleFunc("POST /ui/api/apps", s.ui(adminOnly(s.createApp)))
	mux.HandleFunc("GET /ui/api/apps/{slug}", s.ui(s.need(store.LevelView, s.getApp)))
	mux.HandleFunc("DELETE /ui/api/apps/{slug}", s.ui(s.need(store.LevelManage, s.deleteApp)))
	mux.HandleFunc("POST /ui/api/apps/{slug}/key", s.ui(s.need(store.LevelManage, s.rotateKey)))
	mux.HandleFunc("PUT /ui/api/apps/{slug}/schema", s.ui(s.need(store.LevelManage, s.putSchemaUI)))
	mux.HandleFunc("PATCH /ui/api/apps/{slug}/values", s.ui(s.need(store.LevelEdit, s.patchValuesUI)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/history", s.ui(s.need(store.LevelView, s.history)))
	mux.HandleFunc("POST /ui/api/apps/{slug}/history/{id}/revert", s.ui(s.need(store.LevelEdit, s.revert)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/metrics", s.ui(s.need(store.LevelView, s.metricsInfo)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/metrics/query", s.ui(s.need(store.LevelView, s.queryMetric)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/scopes", s.ui(s.need(store.LevelView, s.listScopes)))
	mux.HandleFunc("POST /ui/api/apps/{slug}/scopes", s.ui(s.need(store.LevelEdit, s.addScope)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/scopes/{scope}", s.ui(s.need(store.LevelView, s.getScope)))
	mux.HandleFunc("PATCH /ui/api/apps/{slug}/scopes/{scope}", s.ui(s.need(store.LevelEdit, s.patchScope)))
	mux.HandleFunc("DELETE /ui/api/apps/{slug}/scopes/{scope}", s.ui(s.need(store.LevelEdit, s.deleteScope)))
	mux.HandleFunc("POST /ui/api/apps/{slug}/actions/{action}", s.ui(s.need(store.LevelEdit, s.runAction)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/runs", s.ui(s.need(store.LevelView, s.listRuns)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/alerts", s.ui(s.need(store.LevelView, s.listRules)))
	mux.HandleFunc("POST /ui/api/apps/{slug}/alerts", s.ui(s.need(store.LevelManage, s.createRule)))
	mux.HandleFunc("GET /ui/api/apps/{slug}/alerts/events", s.ui(s.need(store.LevelView, s.listAlertEvents)))
	mux.HandleFunc("PATCH /ui/api/apps/{slug}/alerts/{id}", s.ui(s.need(store.LevelManage, s.updateRule)))
	mux.HandleFunc("DELETE /ui/api/apps/{slug}/alerts/{id}", s.ui(s.need(store.LevelManage, s.deleteRule)))
	mux.HandleFunc("GET /ui/api/channels", s.ui(s.listChannelNames))
	mux.HandleFunc("GET /ui/api/admin/channels", s.ui(adminOnly(s.listChannels)))
	mux.HandleFunc("POST /ui/api/admin/channels", s.ui(adminOnly(s.createChannel)))
	mux.HandleFunc("PATCH /ui/api/admin/channels/{id}", s.ui(adminOnly(s.updateChannel)))
	mux.HandleFunc("DELETE /ui/api/admin/channels/{id}", s.ui(adminOnly(s.deleteChannel)))
	mux.HandleFunc("POST /ui/api/admin/channels/{id}/test", s.ui(adminOnly(s.testChannel)))
	mux.HandleFunc("GET /ui/events", s.ui(s.events))

	// App API (Bearer API key).
	mux.HandleFunc("GET /v1/ws", s.ws)
	mux.HandleFunc("GET /v1/settings", s.appAuth(s.getSettings))
	mux.HandleFunc("POST /v1/settings", s.appAuth(s.postSettings))
	mux.HandleFunc("PUT /v1/schema", s.appAuth(s.putSchemaApp))
	mux.HandleFunc("POST /v1/metrics", s.appAuth(s.postMetrics))
	mux.HandleFunc("POST /v1/scopes", s.appAuth(s.postScopes))

	// Integration guide for people and coding agents.
	mux.HandleFunc("GET /skill.md", s.skill)
	mux.HandleFunc("GET /skill/{file}", s.skill)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("/ui/api/", func(w http.ResponseWriter, r *http.Request) { jsonErr(w, http.StatusNotFound, "not found") })
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) { jsonErr(w, http.StatusNotFound, "not found") })
	mux.Handle("/", s.static())
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) static() http.Handler {
	if s.Static == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "dashboard not built (run npm run build in web/)", http.StatusNotFound)
		})
	}
	files := http.FileServerFS(s.Static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(s.Static, p); err == nil {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback.
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.Static, "index.html")
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

// saveErr maps service errors to HTTP responses.
func saveErr(w http.ResponseWriter, err error) {
	var fe schema.FieldErrors
	switch {
	case errors.As(err, &fe):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "some values are not valid", "errors": fe})
	case errors.Is(err, core.ErrNoSchema):
		jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		jsonErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, core.ErrNoInstance):
		jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, core.ErrUnknownAction):
		jsonErr(w, http.StatusNotFound, err.Error())
	case errors.As(err, new(core.InputError)):
		jsonErr(w, http.StatusBadRequest, err.Error())
	default:
		jsonErr(w, http.StatusInternalServerError, "internal error")
	}
}

type uiCtx struct {
	user     *store.User
	csrf     string
	viaToken bool // personal API token instead of a browser session
}

type uiHandler func(w http.ResponseWriter, r *http.Request, u uiCtx)

// ui checks a browser session (cookie + CSRF header on writes) or a personal
// API token (Authorization: Bearer ayu_...).
func (s *Server) ui(h uiHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && strings.HasPrefix(tok, "ayu_") {
			u, err := s.Svc.Store.UserByToken(HashKey(strings.TrimSpace(tok)))
			if err != nil {
				jsonErr(w, http.StatusUnauthorized, "invalid API token")
				return
			}
			h(w, r, uiCtx{user: u, viaToken: true})
			return
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			jsonErr(w, http.StatusUnauthorized, "not signed in")
			return
		}
		u, csrf, err := s.Svc.Store.Session(sha(c.Value))
		if err != nil {
			jsonErr(w, http.StatusUnauthorized, "not signed in")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			got := r.Header.Get("X-CSRF-Token")
			if got == "" || got != csrf {
				jsonErr(w, http.StatusForbidden, "missing or wrong CSRF token")
				return
			}
		}
		h(w, r, uiCtx{user: u, csrf: csrf})
	}
}

// browserOnly refuses personal API tokens (for passwords, passkeys and tokens).
func browserOnly(h uiHandler) uiHandler {
	return func(w http.ResponseWriter, r *http.Request, u uiCtx) {
		if u.viaToken {
			jsonErr(w, http.StatusForbidden, "sign in with the dashboard to do this")
			return
		}
		h(w, r, u)
	}
}

// startSession signs a user in and writes the login response.
func (s *Server) startSession(w http.ResponseWriter, u *store.User) {
	token, csrf := randomToken(32), randomToken(24)
	if err := s.Svc.Store.CreateSession(sha(token), u.ID, csrf, time.Now().Add(sessionTTL)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.SecureCookie, MaxAge: int(sessionTTL.Seconds())})
	writeJSON(w, http.StatusOK, s.meBody(u, csrf))
}

func (s *Server) meBody(u *store.User, csrf string) map[string]any {
	return map[string]any{"user": u.Username, "id": u.ID, "role": u.Role, "csrf": csrf, "public_url": s.PublicURL}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimit.allow(clientIP(r, s.TrustProxy)) {
		jsonErr(w, http.StatusTooManyRequests, errRateLimited.Error())
		return
	}
	var req struct{ Username, Password string }
	if !readJSON(w, r, &req) {
		return
	}
	u, err := s.Svc.Store.UserByName(req.Username)
	if err != nil {
		CheckPassword(req.Password, dummyHash)
		jsonErr(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	if !CheckPassword(req.Password, u.PassHash) {
		jsonErr(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	s.startSession(w, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.Svc.Store.DeleteSession(sha(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, u uiCtx) {
	writeJSON(w, http.StatusOK, s.meBody(u.user, u.csrf))
}

type appView struct {
	*store.App
	Online    int    `json:"online"`
	HasSchema bool   `json:"has_schema"`
	Access    string `json:"access"`
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request, u uiCtx) {
	apps, err := s.Svc.Store.ListApps()
	if err != nil {
		saveErr(w, err)
		return
	}
	acc := map[string]string{}
	if !u.user.IsAdmin() {
		if acc, err = s.Svc.Store.AccessMap(u.user.ID); err != nil {
			saveErr(w, err)
			return
		}
	}
	out := []appView{}
	for _, a := range apps {
		lvl := store.LevelManage
		if !u.user.IsAdmin() {
			lvl = acc[a.Slug]
		}
		if lvl == store.LevelNone {
			continue
		}
		out = append(out, appView{App: a, Online: s.Svc.Online(a.Slug), HasSchema: a.SchemaHash != "", Access: lvl})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	var req struct {
		Slug, Name string
		Schema     json.RawMessage
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Slug = strings.TrimSpace(req.Slug)
	if !schema.SlugRe.MatchString(req.Slug) {
		jsonErr(w, http.StatusBadRequest, "id must start with a letter and use only lowercase letters, digits, - or _")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = req.Slug
	}
	if _, err := s.Svc.Store.GetApp(req.Slug); err == nil {
		jsonErr(w, http.StatusConflict, "an app with this id already exists")
		return
	}
	key := NewAppKey(req.Slug)
	if err := s.Svc.Store.CreateApp(req.Slug, strings.TrimSpace(req.Name), HashKey(key)); err != nil {
		saveErr(w, err)
		return
	}
	if len(req.Schema) > 0 && string(req.Schema) != "null" {
		if _, err := s.Svc.SetSchema(r.Context(), req.Slug, "dashboard", req.Schema); err != nil {
			s.Svc.Store.DeleteApp(req.Slug)
			jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	s.Svc.Emit(core.Event{Type: "apps"})
	writeJSON(w, http.StatusCreated, map[string]string{"slug": req.Slug, "key": key})
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request, u uiCtx) {
	slug := r.PathValue("slug")
	a, err := s.Svc.Store.GetApp(slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	sc, err := s.Svc.Schema(slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	vals, secrets, rev, err := s.Svc.UIValues(slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	var sj any
	if sc != nil {
		sj = json.RawMessage(sc.Canonical())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app": a, "schema": sj, "values": vals, "secrets_set": secrets, "rev": rev, "instances": s.Svc.Peers(slug),
		"access": s.level(u.user, slug),
	})
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	slug := r.PathValue("slug")
	s.Svc.Kick(slug, "app_deleted", "app deleted")
	if err := s.Svc.Store.DeleteApp(slug); err != nil {
		saveErr(w, err)
		return
	}
	s.Svc.Forget(slug)
	s.Svc.Emit(core.Event{Type: "apps"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) rotateKey(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	slug := r.PathValue("slug")
	key := NewAppKey(slug)
	if err := s.Svc.Store.SetAppKey(slug, HashKey(key)); err != nil {
		saveErr(w, err)
		return
	}
	s.Svc.Kick(slug, "key_revoked", "API key was rotated")
	writeJSON(w, http.StatusOK, map[string]string{"key": key})
}

func (s *Server) putSchemaUI(w http.ResponseWriter, r *http.Request, u uiCtx) {
	s.putSchema(w, r, r.PathValue("slug"), u.user.Username)
}

func (s *Server) putSchema(w http.ResponseWriter, r *http.Request, slug, actor string) {
	if _, err := s.Svc.Store.GetApp(slug); err != nil {
		saveErr(w, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "could not read body")
		return
	}
	changed, err := s.Svc.SetSchema(r.Context(), slug, actor, body)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"changed": changed})
}

func (s *Server) patchValuesUI(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var req struct {
		Values map[string]json.RawMessage `json:"values"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	rev, err := s.Svc.Save(r.Context(), r.PathValue("slug"), u.user.Username, req.Values)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"rev": rev})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	slug := r.PathValue("slug")
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	cs, err := s.Svc.Store.History(slug, before, limit)
	if err != nil {
		saveErr(w, err)
		return
	}
	sc, _ := s.Svc.Schema(slug)
	for i := range cs {
		if sc == nil {
			continue
		}
		if f, ok := sc.Field(cs[i].Key); ok && f.Type == schema.TypeSecret {
			cs[i].Old, cs[i].New = maskSecret(cs[i].Old), maskSecret(cs[i].New)
		}
	}
	if cs == nil {
		cs = []store.Change{}
	}
	writeJSON(w, http.StatusOK, cs)
}

func maskSecret(v json.RawMessage) json.RawMessage {
	if v == nil {
		return nil
	}
	if string(v) == `""` || string(v) == "null" {
		return v
	}
	return json.RawMessage(`"••••••"`)
}

func (s *Server) revert(w http.ResponseWriter, r *http.Request, u uiCtx) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	rev, err := s.Svc.Revert(r.Context(), r.PathValue("slug"), u.user.Username, id)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"rev": rev})
}

// events streams UI events over SSE.
func (s *Server) events(w http.ResponseWriter, r *http.Request, u uiCtx) {
	fl, ok := w.(http.Flusher)
	if !ok {
		jsonErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, cancel := s.Svc.Subscribe()
	defer cancel()
	io.WriteString(w, ": hi\n\n")
	fl.Flush()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			io.WriteString(w, ": ping\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.App != "" && s.level(u.user, e.App) == store.LevelNone {
				continue
			}
			if e.Type == "users" && !u.user.IsAdmin() {
				continue
			}
			b, _ := json.Marshal(e)
			io.WriteString(w, "data: ")
			w.Write(b)
			io.WriteString(w, "\n\n")
			fl.Flush()
		}
	}
}

type appKeyCtx struct{}

func (s *Server) appFromRequest(r *http.Request) (*store.App, bool) {
	h := r.Header.Get("Authorization")
	key, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || key == "" {
		return nil, false
	}
	a, err := s.Svc.Store.AppByKeyHash(HashKey(strings.TrimSpace(key)))
	return a, err == nil
}

func (s *Server) appAuth(h func(http.ResponseWriter, *http.Request, *store.App)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := s.appFromRequest(r)
		if !ok {
			jsonErr(w, http.StatusUnauthorized, "missing or invalid API key")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), appKeyCtx{}, a)), a)
	}
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request, a *store.App) {
	vals, rev, err := s.Svc.Values(a.Slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	ovr, err := s.Svc.Overrides(a.Slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rev": rev, "values": vals, "scoped": ovr})
}

func (s *Server) postSettings(w http.ResponseWriter, r *http.Request, a *store.App) {
	var req struct {
		Values map[string]json.RawMessage `json:"values"`
		Scope  string                     `json:"scope"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	actor := "app"
	if who := r.Header.Get("X-Ayar-Actor"); who != "" && len(who) < 64 {
		actor = "app:" + who
	}
	var rev int64
	var err error
	if req.Scope != "" {
		rev, err = s.Svc.SaveScope(r.Context(), a.Slug, actor, req.Scope, req.Values, true)
	} else {
		rev, err = s.Svc.SaveApp(r.Context(), a.Slug, actor, req.Values)
	}
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"rev": rev})
}

func (s *Server) putSchemaApp(w http.ResponseWriter, r *http.Request, a *store.App) {
	s.putSchema(w, r, a.Slug, "app")
}
