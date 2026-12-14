package web

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/notify"
	"github.com/mantikafasi/ayar/internal/store"
)

func channelView(c *store.Channel) map[string]any {
	return map[string]any{"id": c.ID, "name": c.Name, "kind": c.Kind, "target": notify.Mask(c.URL),
		"created_at": time.Unix(c.CreatedAt, 0).UTC().Format(time.RFC3339)}
}

// alertErr is saveErr plus the alert-specific errors.
func alertErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNameTaken):
		jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrSecretKey):
		jsonErr(w, http.StatusInternalServerError, err.Error())
	default:
		saveErr(w, err)
	}
}

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	cs, err := s.Svc.Store.Channels()
	if err != nil {
		alertErr(w, err)
		return
	}
	out := []map[string]any{}
	for _, c := range cs {
		out = append(out, channelView(c))
	}
	writeJSON(w, http.StatusOK, out)
}

// listChannelNames is the picker list for rule editors (any signed-in user).
func (s *Server) listChannelNames(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	cs, err := s.Svc.Store.Channels()
	if err != nil {
		alertErr(w, err)
		return
	}
	out := []map[string]any{}
	for _, c := range cs {
		out = append(out, map[string]any{"id": c.ID, "name": c.Name, "kind": c.Kind})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createChannel(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	var req struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		URL  string `json:"url"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	c, err := s.Svc.CreateChannel(req.Name, req.Kind, req.URL)
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, channelView(c))
}

func (s *Server) updateChannel(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Name *string `json:"name"`
		URL  *string `json:"url"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	c, err := s.Svc.UpdateChannel(id, req.Name, req.URL)
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channelView(c))
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Svc.DeleteChannel(id); err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) testChannel(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Svc.TestChannel(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSecretKey) {
			alertErr(w, err)
			return
		}
		jsonErr(w, http.StatusBadGateway, "sending failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	rules, err := s.Svc.Store.Rules(r.PathValue("slug"))
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request, u uiCtx) {
	var in core.RuleInput
	if !readJSON(w, r, &in) {
		return
	}
	rule, err := s.Svc.CreateRule(r.PathValue("slug"), u.user.Username, in)
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in core.RuleInput
	if !readJSON(w, r, &in) {
		return
	}
	rule, err := s.Svc.UpdateRule(r.PathValue("slug"), id, in)
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Svc.DeleteRule(r.PathValue("slug"), id); err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listAlertEvents(w http.ResponseWriter, r *http.Request, _ uiCtx) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evs, err := s.Svc.Store.AlertEvents(r.PathValue("slug"), limit)
	if err != nil {
		alertErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, evs)
}
