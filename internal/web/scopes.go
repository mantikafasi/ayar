package web

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"

	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/proto"
)

// scopeView is a scope with its overrides; secret values are hidden.
type scopeView struct {
	store.Scope
	Values     map[string]json.RawMessage `json:"values"`
	SecretsSet []string                   `json:"secrets_set"`
}

func (s *Server) scopeViews(slug string) ([]scopeView, error) {
	list, err := s.Svc.Store.Scopes(slug)
	if err != nil {
		return nil, err
	}
	ovr, err := s.Svc.Overrides(slug)
	if err != nil {
		return nil, err
	}
	sc, _ := s.Svc.Schema(slug)
	known := map[string]bool{}
	out := make([]scopeView, 0, len(list))
	for _, x := range list {
		known[x.ID] = true
		out = append(out, maskScope(sc, x, ovr[x.ID]))
	}
	for id, vals := range ovr { // overrides without a scope row
		if !known[id] {
			out = append(out, maskScope(sc, store.Scope{ID: id, Overrides: len(vals)}, vals))
		}
	}
	return out, nil
}

func maskScope(sc *schema.Schema, x store.Scope, vals map[string]json.RawMessage) scopeView {
	v := scopeView{Scope: x, Values: map[string]json.RawMessage{}, SecretsSet: []string{}}
	x.Overrides = len(vals)
	v.Scope.Overrides = len(vals)
	for k, val := range vals {
		if f, ok := sc.Field(k); ok && f.Type == schema.TypeSecret {
			if string(val) != `""` {
				v.SecretsSet = append(v.SecretsSet, k)
			}
			val = json.RawMessage("null")
		}
		v.Values[k] = val
	}
	sort.Strings(v.SecretsSet)
	return v
}

func (s *Server) listScopes(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	list, err := s.scopeViews(r.PathValue("slug"))
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getScope(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	list, err := s.scopeViews(r.PathValue("slug"))
	if err != nil {
		saveErr(w, err)
		return
	}
	for _, x := range list {
		if x.ID == r.PathValue("scope") {
			writeJSON(w, http.StatusOK, x)
			return
		}
	}
	jsonErr(w, http.StatusNotFound, "not found")
}

func (s *Server) addScope(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Svc.AddScope(r.PathValue("slug"), u.user.Username, req.ID, req.Name); err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": req.ID})
}

func (s *Server) patchScope(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var req struct {
		Name   *string                    `json:"name"`
		Values map[string]json.RawMessage `json:"values"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	slug, scope := r.PathValue("slug"), r.PathValue("scope")
	if req.Name != nil {
		if err := s.Svc.AddScope(slug, u.user.Username, scope, *req.Name); err != nil {
			saveErr(w, err)
			return
		}
	}
	var rev int64
	if len(req.Values) > 0 {
		var err error
		rev, err = s.Svc.SaveScope(r.Context(), slug, u.user.Username, scope, req.Values, false)
		if err != nil {
			saveErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]int64{"rev": rev})
}

func (s *Server) deleteScope(w http.ResponseWriter, r *http.Request, u uiCtx) {
	if err := s.Svc.DeleteScope(r.Context(), r.PathValue("slug"), u.user.Username, r.PathValue("scope")); err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) runAction(w http.ResponseWriter, r *http.Request, u uiCtx) {
	slug, id := r.PathValue("slug"), r.PathValue("action")
	sc, err := s.Svc.Schema(slug)
	if err != nil {
		saveErr(w, err)
		return
	}
	if sc != nil {
		if a, ok := sc.Action(id); ok && store.LevelRank(s.level(u.user, slug)) < store.LevelRank(a.Access) {
			jsonErr(w, http.StatusForbidden, "you need "+a.Access+" access to run this")
			return
		}
	}
	var req struct {
		Params map[string]json.RawMessage `json:"params"`
		Scope  string                     `json:"scope"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	run, err := s.Svc.RunAction(slug, u.user.Username, id, req.Scope, req.Params)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	runs, err := s.Svc.Store.Runs(r.PathValue("slug"), limit)
	if err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) postScopes(w http.ResponseWriter, r *http.Request, a *store.App) {
	var req struct {
		Scopes []proto.ScopeInfo `json:"scopes"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Svc.ReportScopes(a.Slug, "app", req.Scopes); err != nil {
		saveErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
