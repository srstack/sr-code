package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Receipts outlive the HTTP connection, but not the server or the in-memory
// send queue. Only the request fingerprint and submission result are cached.
type receiptKey struct{ session, request string }
type receipt struct {
	fingerprint [32]byte
	done        chan struct{}
	status      string
	queued      bool
	err         error
	expires     time.Time
}
type receipts struct {
	mu      sync.Mutex
	entries map[receiptKey]*receipt
}

func (s *Server) handleReceipt(w http.ResponseWriter, r *http.Request) {
	s.submitOnce(w, r, sendRequest{RequestID: r.PathValue("request")}, "")
}

func (s *Server) submitOnce(w http.ResponseWriter, r *http.Request, req sendRequest, action string) {
	id := r.PathValue("id")
	rec := &receipt{done: make(chan struct{}), status: action}
	if req.RequestID != "" {
		if len(req.RequestID) > 100 {
			writeErr(w, 400, "Invalid request ID")
			return
		}
		encoded, _ := json.Marshal(req)
		rec.fingerprint = sha256.Sum256(encoded)
		key := receiptKey{id, req.RequestID}
		store := &s.receipts
		store.mu.Lock()
		if store.entries == nil {
			store.entries = map[receiptKey]*receipt{}
		}
		now := time.Now()
		if old := store.entries[key]; old != nil && (old.expires.IsZero() || old.expires.After(now)) {
			store.mu.Unlock()
			if action != "" && (old.status != action || old.fingerprint != rec.fingerprint) {
				writeErr(w, 409, "Request ID already used")
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-old.done:
			}
			s.writeReceipt(w, id, old)
			return
		}
		if action == "" {
			store.mu.Unlock()
			writeErr(w, 404, "Delivery not confirmed")
			return
		}
		if len(store.entries) >= 1024 {
			var oldest *receipt
			var candidate receiptKey
			for k, v := range store.entries {
				if v.expires.IsZero() {
					continue
				}
				if now.After(v.expires) {
					delete(store.entries, k)
					continue
				}
				if oldest == nil || v.expires.Before(oldest.expires) {
					oldest = v
					candidate = k
				}
			}
			if len(store.entries) >= 1024 {
				if oldest == nil {
					store.mu.Unlock()
					writeErr(w, 429, "Too many pending sends")
					return
				}
				delete(store.entries, candidate)
			}
		}
		store.entries[key] = rec
		store.mu.Unlock()
	}
	if action == "injected" {
		// A client disconnect must not interrupt an injection already accepted
		// by the ACP process. Router.Insert bounds the lifetime of this operation.
		rec.err = s.router.Insert(context.WithoutCancel(r.Context()), id, req.After, req.Text, req.Item)
	} else {
		rec.queued, rec.err = s.router.Submit(id, req.Text, req.Model, req.After)
	}
	if req.RequestID != "" {
		s.receipts.mu.Lock()
		rec.expires = time.Now().Add(15 * time.Minute)
		close(rec.done)
		s.receipts.mu.Unlock()
	}
	s.writeReceipt(w, id, rec)
}

func (s *Server) writeReceipt(w http.ResponseWriter, id string, rec *receipt) {
	w.Header().Set("Cache-Control", "no-store")
	if rec.err != nil {
		s.sendFailure(w, id, rec.err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": rec.status, "queued": rec.queued, "state": s.router.SendState(id)})
}
