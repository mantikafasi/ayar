package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/proto"
)

// MaxScopesPerMessage limits one scopes report.
const MaxScopesPerMessage = 1000

// ReportScopes records scopes an app knows about (for example the servers a
// bot is in), so they can be picked in the dashboard.
func (s *Service) ReportScopes(slug, actor string, list []proto.ScopeInfo) error {
	if len(list) > MaxScopesPerMessage {
		return inputErr("at most %d scopes per message", MaxScopesPerMessage)
	}
	for i, sc := range list {
		if !schema.ScopeIDRe.MatchString(sc.ID) {
			return inputErr("scope %d: id must be 1-128 letters, digits or _ . : @ -", i+1)
		}
		if len(sc.Name) > 200 {
			return inputErr("scope %d: name is longer than 200 characters", i+1)
		}
	}
	for _, sc := range list {
		if err := s.Store.UpsertScope(slug, sc.ID, strings.TrimSpace(sc.Name), actor, true); err != nil {
			return err
		}
	}
	if len(list) > 0 {
		s.emit(Event{Type: "scopes", App: slug})
	}
	return nil
}

// AddScope adds a scope from the dashboard.
func (s *Service) AddScope(slug, actor, id, name string) error {
	if !schema.ScopeIDRe.MatchString(id) {
		return inputErr("id must be 1-128 letters, digits or _ . : @ -")
	}
	if err := s.Store.UpsertScope(slug, id, strings.TrimSpace(name), actor, false); err != nil {
		return err
	}
	s.emit(Event{Type: "scopes", App: slug})
	return nil
}

// DeleteScope removes a scope and all its overrides; connected apps get the
// removals as normal changes.
func (s *Service) DeleteScope(ctx context.Context, slug, actor, id string) error {
	unlock := s.lock(slug)
	sc, err := s.Schema(slug)
	if err != nil {
		unlock()
		return err
	}
	ovr, err := s.Store.Overrides(slug)
	if err != nil {
		unlock()
		return err
	}
	var edits []store.Edit
	for k := range ovr[id] {
		edits = append(edits, store.Edit{Scope: id, Key: k, Delete: true, Note: "scope removed"})
	}
	if len(edits) > 0 {
		rev, changes, err := s.Store.Apply(ctx, slug, actor, edits, "", nil)
		if err != nil {
			unlock()
			return err
		}
		if sc != nil {
			s.publish(slug, sc, rev, changes, actor)
		}
	}
	unlock()
	if err := s.Store.DeleteScope(slug, id); err != nil {
		return err
	}
	s.emit(Event{Type: "scopes", App: slug})
	return nil
}

// InputError is a mistake in what the caller sent; the message is for them.
type InputError string

func (e InputError) Error() string { return string(e) }

func inputErr(format string, args ...any) error { return InputError(fmt.Sprintf(format, args...)) }
