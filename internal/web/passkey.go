package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/store"
)

// Passkeys (WebAuthn). Browsers only allow them on https pages or on
// localhost. The relying party is the host of AYAR_PUBLIC_URL, or the host the
// browser used when that isn't set.

const (
	ceremonyCookie = "ayar_webauthn"
	ceremonyTTL    = 5 * time.Minute
)

type ceremony struct {
	data    webauthn.SessionData
	userID  int64 // 0 for sign-in
	expires time.Time
}

// ceremonies holds the challenge of each passkey sign-in or sign-up in progress.
type ceremonies struct {
	mu sync.Mutex
	m  map[string]ceremony
}

func newCeremonies() *ceremonies { return &ceremonies{m: map[string]ceremony{}} }

func (c *ceremonies) put(w http.ResponseWriter, secure bool, cer ceremony) {
	id := randomToken(24)
	c.mu.Lock()
	now := time.Now()
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
	cer.expires = now.Add(ceremonyTTL)
	c.m[id] = cer
	c.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: ceremonyCookie, Value: id, Path: "/ui/api/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: secure, MaxAge: int(ceremonyTTL.Seconds())})
}

// take returns and forgets the ceremony named by the request's cookie.
func (c *ceremonies) take(w http.ResponseWriter, r *http.Request) (ceremony, bool) {
	ck, err := r.Cookie(ceremonyCookie)
	if err != nil {
		return ceremony{}, false
	}
	http.SetCookie(w, &http.Cookie{Name: ceremonyCookie, Value: "", Path: "/ui/api/", HttpOnly: true, MaxAge: -1})
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.m[ck.Value]
	delete(c.m, ck.Value)
	if !ok || time.Now().After(cer.expires) {
		return ceremony{}, false
	}
	return cer, true
}

// relyingParty builds the WebAuthn config for this request.
func (s *Server) relyingParty(r *http.Request) (*webauthn.WebAuthn, error) {
	var origin string
	if s.PublicURL != "" {
		u, err := url.Parse(s.PublicURL)
		if err != nil {
			return nil, err
		}
		origin = u.Scheme + "://" + u.Host
	} else {
		scheme := "http"
		if r.TLS != nil || (s.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https") {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	u, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
		return nil, errPasskeyHost
	}
	return webauthn.New(&webauthn.Config{
		RPID:          host,
		RPDisplayName: "Settings dashboard",
		RPOrigins:     []string{origin},
	})
}

type passkeyErr string

func (e passkeyErr) Error() string { return string(e) }

const errPasskeyHost = passkeyErr("passkeys need a host name (or localhost), not an IP address; set AYAR_PUBLIC_URL")

// waUser adapts a store user to the webauthn.User interface.
type waUser struct {
	u     *store.User
	creds []webauthn.Credential
}

func (w *waUser) WebAuthnID() []byte                         { return w.u.WebAuthnID }
func (w *waUser) WebAuthnName() string                       { return w.u.Username }
func (w *waUser) WebAuthnDisplayName() string                { return w.u.Username }
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (s *Server) loadWAUser(u *store.User) (*waUser, error) {
	pks, err := s.Svc.Store.Passkeys(u.ID)
	if err != nil {
		return nil, err
	}
	wu := &waUser{u: u}
	for _, p := range pks {
		var c webauthn.Credential
		if json.Unmarshal(p.Data, &c) == nil {
			wu.creds = append(wu.creds, c)
		}
	}
	return wu, nil
}

func b64(id []byte) string { return base64.RawURLEncoding.EncodeToString(id) }

func (s *Server) listPasskeys(w http.ResponseWriter, r *http.Request, u uiCtx) {
	pks, err := s.Svc.Store.Passkeys(u.user.ID)
	if err != nil {
		saveErr(w, err)
		return
	}
	out := []*store.Passkey{}
	for _, p := range pks {
		p.IDText = b64(p.ID)
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) passkeyAddBegin(w http.ResponseWriter, r *http.Request, u uiCtx) {
	wa, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(u.user.WebAuthnID) == 0 {
		handle := make([]byte, 32)
		rand.Read(handle)
		if err := s.Svc.Store.SetWebAuthnID(u.user.ID, handle); err != nil {
			saveErr(w, err)
			return
		}
		if u.user, err = s.Svc.Store.UserByID(u.user.ID); err != nil {
			saveErr(w, err)
			return
		}
	}
	wu, err := s.loadWAUser(u.user)
	if err != nil {
		saveErr(w, err)
		return
	}
	var exclude []protocol.CredentialDescriptor
	for _, c := range wu.creds {
		exclude = append(exclude, c.Descriptor())
	}
	creation, data, err := wa.BeginRegistration(wu,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(exclude))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "could not start: "+err.Error())
		return
	}
	s.ceremonies.put(w, s.SecureCookie, ceremony{data: *data, userID: u.user.ID})
	writeJSON(w, http.StatusOK, creation)
}

func (s *Server) passkeyAddFinish(w http.ResponseWriter, r *http.Request, u uiCtx) {
	cer, ok := s.ceremonies.take(w, r)
	if !ok || cer.userID != u.user.ID {
		jsonErr(w, http.StatusBadRequest, "passkey setup expired, try again")
		return
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wu, err := s.loadWAUser(u.user)
	if err != nil {
		saveErr(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	cred, err := wa.FinishRegistration(wu, cer.data, r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "the browser's answer was not accepted: "+protocolMsg(err))
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" || len(name) > 64 {
		name = "Passkey " + time.Now().Format("2006-01-02")
	}
	data, _ := json.Marshal(cred)
	if err := s.Svc.Store.AddPasskey(u.user.ID, cred.ID, name, data); err != nil {
		jsonErr(w, http.StatusConflict, "this passkey is already saved")
		return
	}
	s.Svc.Emit(core.Event{Type: "users"})
	writeJSON(w, http.StatusCreated, map[string]string{"id": b64(cred.ID), "name": name})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request, u uiCtx) {
	id, err := base64.RawURLEncoding.DecodeString(r.PathValue("id"))
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.Svc.Store.DeletePasskey(u.user.ID, id); err != nil {
		saveErr(w, err)
		return
	}
	s.Svc.Emit(core.Event{Type: "users"})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// passkeyLoginBegin starts a username-less sign-in: the browser offers the
// passkeys it has for this site.
func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimit.allow(clientIP(r, s.TrustProxy)) {
		jsonErr(w, http.StatusTooManyRequests, errRateLimited.Error())
		return
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	assertion, data, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "could not start: "+err.Error())
		return
	}
	s.ceremonies.put(w, s.SecureCookie, ceremony{data: *data})
	writeJSON(w, http.StatusOK, assertion)
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	cer, ok := s.ceremonies.take(w, r)
	if !ok || cer.userID != 0 {
		jsonErr(w, http.StatusBadRequest, "sign-in expired, try again")
		return
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var found *store.User
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		u, err := s.Svc.Store.UserByWebAuthnID(userHandle)
		if err != nil {
			return nil, err
		}
		found = u
		return s.loadWAUser(u)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	_, cred, err := wa.FinishPasskeyLogin(handler, cer.data, r)
	if err != nil || found == nil {
		jsonErr(w, http.StatusUnauthorized, "that passkey did not work here")
		return
	}
	if cred.Authenticator.CloneWarning {
		jsonErr(w, http.StatusUnauthorized, "this passkey looks copied; remove it and add it again")
		return
	}
	data, _ := json.Marshal(cred)
	s.Svc.Store.UpdatePasskey(cred.ID, data)
	s.startSession(w, found)
}

// protocolMsg returns the useful part of a webauthn error.
func protocolMsg(err error) string {
	if pe, ok := err.(*protocol.Error); ok && pe.DevInfo != "" {
		return pe.Details + " (" + pe.DevInfo + ")"
	}
	return err.Error()
}
