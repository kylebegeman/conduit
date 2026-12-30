// Package engine embeds CLIProxyAPI behind Conduit's admission and account policy.
package engine

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

type contextKey struct{}
type access struct {
	management bool
	session    *Session
}

func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, contextKey{}, access{session: s})
}

func permitted(r *http.Request) bool {
	a, ok := r.Context().Value(contextKey{}).(access)
	if !ok {
		return false
	}
	route := r.Method + " " + r.URL.Path
	if a.management {
		switch route {
		case "GET /v8/management/credentials", "GET /v8/management/credentials/models",
			"DELETE /v8/management/credentials", "PATCH /v8/management/credentials/fields", "PATCH /v8/management/credentials/status",
			"POST /v8/management/requests/api-call", "POST /v8/management/routing/cooldown/reset", "GET /v8/management/oauth/auth-url",
			"GET /v8/management/oauth/status", "POST /v8/management/oauth/callback",
			"DELETE /v8/management/oauth/session":
			return true
		}
		return false
	}
	if route == "GET /v1/models" {
		return true
	}
	if a.session == nil {
		return false
	}
	switch route {
	case "GET /v1/responses", "POST /v1/responses", "POST /v1/chat/completions", "POST /v1/messages", "POST /v1/messages/count_tokens":
		return true
	}
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1beta/models/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), "/")
}

// Each private request gets one connection, including upgrades. A transport
// shared across callers could attach a pooled connection to the wrong lease.
type transport struct {
	service    *Engine
	management bool
}

func (tr transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "http" || req.URL.Host != "engine.invalid" || req.URL.User != nil {
		return nil, errors.New("invalid embedded origin")
	}
	e := tr.service
	handler := e.handler.Load()
	if handler == nil {
		return nil, errors.New("engine unavailable")
	}
	a, _ := req.Context().Value(contextKey{}).(access)
	a.management = tr.management
	rt := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true,
		ResponseHeaderTimeout: e.timeout,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			client, server := net.Pipe()
			l := &oneConn{conn: server}
			srv := &http.Server{
				Handler:           handler,
				ReadHeaderTimeout: 15 * time.Second,
				ErrorLog:          log.New(io.Discard, "", 0),
				ConnContext:       func(ctx context.Context, _ net.Conn) context.Context { return context.WithValue(ctx, contextKey{}, a) },
			}
			go srv.Serve(l)
			return client, nil
		},
	}
	r := req.Clone(req.Context())
	if !tr.management {
		r.Header.Del("X-Api-Key")
		r.Header.Del("X-Goog-Api-Key")
		r.Header.Set("Authorization", "Bearer "+e.key)
	}
	return rt.RoundTrip(r)
}

type oneConn struct{ conn net.Conn }

func (l *oneConn) Accept() (net.Conn, error) {
	c := l.conn
	if c == nil {
		return nil, net.ErrClosed
	}
	l.conn = nil
	return &privateConn{c}, nil
}
func (*oneConn) Close() error   { return nil }
func (*oneConn) Addr() net.Addr { return loopback() }
func loopback() net.Addr        { return &net.TCPAddr{IP: net.IPv6loopback} }

type privateConn struct{ net.Conn }

func (privateConn) RemoteAddr() net.Addr { return loopback() }
