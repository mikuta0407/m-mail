// Package searchd is a small read-only HTTP API over a notmuch index and
// its Maildirs, used by m-mail as an optional search backend.
package searchd

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/mikuta0407/m-mail/internal/searchindex"
)

const maxRequestBody = 1 << 20

// NewHandler returns the API for the notmuch index of the current user.
func NewHandler(ctx context.Context, cfg *Config) (http.Handler, error) {
	nm, err := newNotmuch(ctx, cfg.Notmuch, cfg.IMAPRoot)
	if err != nil {
		return nil, err
	}
	s := &server{nm: nm}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", s.status)
	mux.HandleFunc("POST /v1/search", s.search)
	mux.HandleFunc("POST /v1/match", s.match)
	mux.HandleFunc("GET /v1/message", s.message)
	return restrict(cfg.AllowFrom, cfg.Token, mux), nil
}

type server struct{ nm *notmuch }

// restrict lets only clients in allow (any if empty) that send token pass.
func restrict(allow []netip.Prefix, token string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(allow, r.RemoteAddr) {
			slog.Warn("client not allowed", "remote", r.RemoteAddr)
			writeError(w, http.StatusForbidden, "FORBIDDEN")
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			slog.Warn("wrong token", "remote", r.RemoteAddr)
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func allowed(allow []netip.Prefix, remoteAddr string) bool {
	if len(allow) == 0 {
		return true
	}
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	addr := ap.Addr().Unmap().WithZone("")
	for _, p := range allow {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	newest, err := s.nm.newest(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, searchindex.Status{Newest: newest})
}

func (s *server) search(w http.ResponseWriter, r *http.Request) {
	var req searchindex.SearchRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Offset < 0 || req.Limit < 1 || req.Limit > searchindex.MaxLimit {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	query, err := buildQuery(req.Criteria, s.nm.imapRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := searchindex.SearchResponse{Messages: []searchindex.Message{}}
	if resp.Total, err = s.nm.count(r.Context(), query); err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Offset < resp.Total {
		ids, err := s.nm.ids(r.Context(), query, req.Offset, req.Limit)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if resp.Messages, err = s.nm.messages(r.Context(), ids); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) match(w http.ResponseWriter, r *http.Request) {
	var req searchindex.MatchRequest
	if !decode(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > searchindex.MaxMatchIDs {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	for _, id := range req.IDs {
		if !searchindex.ValidMessageID(id) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST")
			return
		}
	}
	query, err := buildQuery(req.Criteria, s.nm.imapRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	filter := idsQuery(req.IDs)
	if query != "*" {
		filter += " and " + query
	}
	ids, err := s.nm.ids(r.Context(), filter, 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, searchindex.MatchResponse{IDs: ids})
}

func (s *server) message(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !searchindex.ValidMessageID(id) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	f, err := s.nm.open(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
}

// fail reports err. Search terms and message IDs are not logged.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errUnsearchable):
		writeError(w, http.StatusUnprocessableEntity, searchindex.CodeUnsearchable)
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "NOT_FOUND")
	case r.Context().Err() != nil:
		writeError(w, http.StatusServiceUnavailable, "CANCELLED")
	default:
		slog.Error("request failed", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}
