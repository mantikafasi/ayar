package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/proto"
)

const (
	pingEvery   = 30 * time.Second
	pongTimeout = 30 * time.Second // a ping not answered by then drops the connection (≈60 s silent max)
	sendBuffer  = 64
	writeWait   = 10 * time.Second
)

// PingEvery can be shortened in tests.
var PingEvery = pingEvery

type wsPeer struct {
	c      *websocket.Conn
	send   chan *proto.Message
	closed chan struct{}
	once   sync.Once

	mu   sync.Mutex
	info core.PeerInfo
}

func (p *wsPeer) Send(m *proto.Message) bool {
	select {
	case <-p.closed:
		return false
	default:
	}
	select {
	case p.send <- m:
		return true
	default:
		// Too slow to keep up: drop it; the SDK reconnects and resyncs.
		p.Close(int(websocket.StatusTryAgainLater), "too slow, reconnect")
		return false
	}
}

func (p *wsPeer) Close(code int, reason string) {
	p.once.Do(func() {
		close(p.closed)
		go func() {
			// Give the writer a moment to flush a queued error message.
			time.Sleep(100 * time.Millisecond)
			p.c.Close(websocket.StatusCode(code), reason)
		}()
	})
}

func (p *wsPeer) Info() core.PeerInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

func (p *wsPeer) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-p.send:
			if err := p.write(ctx, m); err != nil {
				p.Close(int(websocket.StatusGoingAway), "write failed")
				return
			}
		case <-p.closed:
			// Flush whatever is queued (e.g. a final error), then stop.
			for {
				select {
				case m := <-p.send:
					p.write(ctx, m)
				default:
					return
				}
			}
		}
	}
}

func (p *wsPeer) write(ctx context.Context, m *proto.Message) error {
	wctx, cancel := context.WithTimeout(ctx, writeWait)
	defer cancel()
	return wsjson.Write(wctx, p.c, m)
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	app, ok := s.appFromRequest(r)
	if !ok {
		jsonErr(w, http.StatusUnauthorized, "missing or invalid API key")
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.Subprotocol}})
	if err != nil {
		return
	}
	if c.Subprotocol() != proto.Subprotocol {
		c.Close(websocket.StatusPolicyViolation, "use subprotocol "+proto.Subprotocol)
		return
	}
	c.SetReadLimit(maxBody)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var hello proto.Message
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	err = wsjson.Read(hctx, c, &hello)
	hcancel()
	if err != nil || hello.T != proto.THello {
		c.Close(websocket.StatusPolicyViolation, "expected hello")
		return
	}
	if hello.Instance == "" {
		hello.Instance = clientIP(r, s.TrustProxy)
	}
	if len(hello.Instance) > 64 {
		hello.Instance = hello.Instance[:64]
	}
	actor := "app:" + hello.Instance
	log := s.Log.With("app", app.Slug, "instance", hello.Instance)

	p := &wsPeer{c: c, send: make(chan *proto.Message, sendBuffer), closed: make(chan struct{}),
		info: core.PeerInfo{Instance: hello.Instance, SDK: hello.SDK, ConnectedAt: time.Now(), AckedRev: hello.LastRev}}
	go p.writer(ctx)

	switch {
	case len(hello.Schema) > 0:
		changed, err := s.Svc.SetSchema(ctx, app.Slug, actor, hello.Schema)
		if err != nil {
			log.Warn("schema rejected", "err", err)
			p.Send(&proto.Message{T: proto.TError, Code: proto.CodeSchemaInvalid, Message: err.Error()})
			p.Close(int(websocket.StatusPolicyViolation), "schema invalid")
			time.Sleep(300 * time.Millisecond)
			return
		}
		if changed {
			log.Info("schema updated")
		}
	case hello.SchemaHash != "":
		cur, _ := s.Svc.Schema(app.Slug)
		if cur == nil || cur.Hash() != hello.SchemaHash {
			p.Send(&proto.Message{T: proto.TError, Code: proto.CodeSchemaNeeded, Message: "schema hash unknown, send the full schema in hello"})
		}
	}

	if err := s.Svc.Attach(app.Slug, p, hello.LastRev); err != nil {
		log.Error("attach", "err", err)
		p.Close(int(websocket.StatusInternalError), "internal error")
		return
	}
	defer s.Svc.Detach(app.Slug, p)
	log.Info("app connected", "last_rev", hello.LastRev, "sdk", hello.SDK)
	defer log.Info("app disconnected")

	// Keepalive.
	go func() {
		t := time.NewTicker(PingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.closed:
				return
			case <-t.C:
				pctx, pc := context.WithTimeout(ctx, pongTimeout)
				err := c.Ping(pctx)
				pc()
				if err != nil {
					p.Close(int(websocket.StatusGoingAway), "ping timeout")
					return
				}
			}
		}
	}()

	for {
		var m proto.Message
		if err := wsjson.Read(ctx, c, &m); err != nil {
			var ce websocket.CloseError
			if !errors.As(err, &ce) && ctx.Err() == nil {
				log.Debug("read", "err", err)
			}
			p.Close(int(websocket.StatusNormalClosure), "")
			return
		}
		switch m.T {
		case proto.TAck:
			p.mu.Lock()
			if m.Rev > p.info.AckedRev {
				p.info.AckedRev = m.Rev
			}
			p.mu.Unlock()
			if len(m.Rejected) > 0 {
				log.Warn("app rejected values", "rev", m.Rev, "rejected", m.Rejected)
				s.Svc.Emit(core.Event{Type: "rejected", App: app.Slug, Data: map[string]any{"instance": hello.Instance, "rev": m.Rev, "errors": m.Rejected}})
			}
		case proto.TSet:
			var rev int64
			var err error
			if m.Scope != "" {
				rev, err = s.Svc.SaveScope(ctx, app.Slug, actor, m.Scope, m.Values, true)
			} else {
				rev, err = s.Svc.SaveApp(ctx, app.Slug, actor, m.Values)
			}
			res := &proto.Message{T: proto.TSetResult, ID: m.ID, Rev: rev}
			if err != nil {
				var fe schema.FieldErrors
				if errors.As(err, &fe) {
					res.Errors = fe
				} else {
					res.Message = err.Error()
				}
			}
			p.Send(res)
		case proto.TMetrics:
			if err := s.Svc.AddMetrics(app.Slug, m.Points); err != nil {
				p.Send(&proto.Message{T: proto.TError, Code: proto.CodeBadMessage, Message: "metrics: " + err.Error()})
			}
		case proto.TScopes:
			if err := s.Svc.ReportScopes(app.Slug, actor, m.Scopes); err != nil {
				p.Send(&proto.Message{T: proto.TError, Code: proto.CodeBadMessage, Message: "scopes: " + err.Error()})
			}
		case proto.TResult:
			if err := s.Svc.ActionResult(app.Slug, p, &m); err != nil {
				p.Send(&proto.Message{T: proto.TError, Code: proto.CodeBadMessage, Message: err.Error()})
			}
		default:
			p.Send(&proto.Message{T: proto.TError, Code: proto.CodeBadMessage, Message: "unknown message type " + m.T})
		}
	}
}
