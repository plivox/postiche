// Package api is the HTTP API: it shows the SMTP queue, manages the accounts
// and reads their mailboxes.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
)

type server struct {
	store *store.Store
}

// Handler returns the API handler. With a token, every request must send it
// as "Authorization: Bearer <token>".
func Handler(st *store.Store, token string) http.Handler {
	s := &server{store: st}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/queue", s.listQueue)
	mux.HandleFunc("DELETE /api/queue", s.purgeQueue)
	mux.HandleFunc("GET /api/queue/{id}", s.getQueueMessage)
	mux.HandleFunc("GET /api/queue/{id}/raw", s.getQueueRaw)
	mux.HandleFunc("DELETE /api/queue/{id}", s.deleteQueueMessage)

	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("POST /api/accounts", s.createAccount)
	mux.HandleFunc("GET /api/accounts/{address}", s.getAccount)
	mux.HandleFunc("DELETE /api/accounts/{address}", s.deleteAccount)
	mux.HandleFunc("POST /api/accounts/{address}/fetch", s.fetch)

	const mailbox = "/api/accounts/{address}/mailboxes/{mailbox}"

	mux.HandleFunc("GET /api/accounts/{address}/mailboxes", s.listMailboxes)
	mux.HandleFunc("GET "+mailbox+"/messages", s.listMessages)
	mux.HandleFunc("GET "+mailbox+"/messages/{uid}", s.getMessage)
	mux.HandleFunc("GET "+mailbox+"/messages/{uid}/raw", s.getMessageRaw)
	mux.HandleFunc("DELETE "+mailbox+"/messages/{uid}", s.deleteMessage)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})

	return withLog(withToken(mux, token))
}

// Run serves the API until ctx is done.
func Run(ctx context.Context, cfg config.APIConfig, st *store.Store) error {
	srv := &http.Server{
		Handler:           Handler(st, cfg.Token),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ln, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		return err
	}

	log.Info().
		Str("server", "api").
		Bool("token", cfg.Token != "").
		Msgf("listening on http://%s/api", cfg.Address)

	errc := make(chan error, 1)

	go func() {
		errc <- srv.Serve(ln)
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info().Str("server", "api").Msg("shutting down")

		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		return srv.Shutdown(shutdownCtx)
	}
}

func withToken(next http.Handler, token string) http.Handler {
	if token == "" {
		return next
	}

	want := []byte("Bearer " + token)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, want) != 1 {
			writeError(w, http.StatusUnauthorized, "missing or wrong token")

			return
		}

		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func withLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(sw, r)

		log.Debug().
			Str("server", "api").
			Str("method", r.Method).
			Str("path", r.URL.Path).
			Int("status", sw.status).
			Dur("duration", time.Since(start)).
			Msg("request")
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeStoreError answers with the status that matches a store error.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		log.Error().Err(err).Str("server", "api").Msg("store error")
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func writeRaw(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "message/rfc822")
	_, _ = w.Write(raw)
}
