package ops

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/kylebegeman/conduit/internal/alerts"
	"github.com/kylebegeman/conduit/internal/pool"
)

func loopbackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func directLoopback(r *http.Request) bool {
	if !loopbackPeer(r) {
		return false
	}
	for h := range r.Header {
		key := strings.ToLower(h)
		if key == "forwarded" || strings.HasPrefix(key, "x-forwarded-") || key == "cf-connecting-ip" || key == "x-real-ip" {
			return false
		}
	}
	return true
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	if s.alerts == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Alert storage is unavailable. Check the state directory and file permissions."})
		return
	}
	canEdit := (s.demo || s.allowAlertChanges && directLoopback(r)) && (s.fc == nil || !s.fc.Listeners.Control.ReadOnly)
	if r.Method == http.MethodPost {
		if !canEdit {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Edit alerts on the primary local dashboard."})
			return
		}
		// Reject partial or misspelled configuration instead of silently
		// dropping rules. Parse errors must never echo posted credentials.
		decode := func(v any) bool {
			raw, err := readControlDocument(r, 256<<10)
			if err != nil {
				return false
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			return dec.Decode(v) == nil
		}
		err := errors.New("Invalid alert request.")
		if r.URL.Path == "/api/alerts/test" {
			var test struct {
				Revision  string `json:"revision"`
				WebhookID string `json:"webhookId"`
			}
			if decode(&test) {
				err = s.alerts.Test(test.Revision, test.WebhookID, s.nowFn())
			}
		} else {
			var config alerts.Config
			if decode(&config) {
				err = s.alerts.Save(config)
			}
		}
		if err != nil {
			status := http.StatusBadRequest
			switch err {
			case alerts.ErrRevision:
				status = http.StatusConflict
			case alerts.ErrRate:
				status = http.StatusTooManyRequests
			case alerts.ErrStorage:
				status = http.StatusInternalServerError
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
	}
	if s.demo {
		s.observeDemoAlerts(s.demoFor(r))
	}
	writeJSONCompressed(w, r, http.StatusOK, s.alerts.View(canEdit))
}

func (s *Server) observeDemoAlerts(d DemoData) {
	var history []pool.HistoryPoint
	for _, h := range d.HistoryByAcct {
		history = append(history, h...)
	}
	_ = s.alerts.Observe(d.Pool, history, d.Traffic, s.nowFn())
}
