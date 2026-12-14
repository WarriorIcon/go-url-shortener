// Package app translates between the shortener's HTTP contract and its link service.
package app

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
)

const redirectRoute = "/r/{code}"

// Service exposes the operations used by the HTTP handlers.
type Service interface {
	Create(ctx context.Context, url string) (string, error)
	Resolve(ctx context.Context, code string) (url string, source string, err error)
	Ready(context.Context) error
	Policy() string
}

//go:embed static/index.html
var index []byte

//go:embed static/app.css
var stylesheet []byte

//go:embed static/app.js
var javascript []byte

// New registers HTTP metrics on the same registry as the link service.
func New(service Service, logger *slog.Logger, registry *prometheus.Registry) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", asset("text/html", index))
	mux.HandleFunc("GET /static/app.css", asset("text/css", stylesheet))
	mux.HandleFunc("GET /static/app.js", asset("text/javascript", javascript))
	mux.HandleFunc("GET /ui-config", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]string{"destination_policy": service.Policy()})
	})
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, map[string]string{"status": "alive"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := service.Ready(r.Context()); err != nil {
			failure(w, err)
			return
		}
		respond(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("POST /links", func(w http.ResponseWriter, r *http.Request) {
		url, ok := decodeURL(http.MaxBytesReader(w, r.Body, 16<<10))
		if !ok {
			failure(w, linkbus.ErrInvalidURL)
			return
		}
		code, err := service.Create(r.Context(), url)
		if err != nil {
			failure(w, err)
			return
		}
		respond(w, http.StatusCreated, map[string]string{
			"code": code, "url": url, "redirect_path": "/r/" + code,
		})
	})
	mux.HandleFunc("GET "+redirectRoute, func(w http.ResponseWriter, r *http.Request) {
		// ServeMux also matches HEAD. Only GET attempts have redirect events.
		// Generate the ID before resolving so failures can be correlated too.
		if r.Method == http.MethodGet {
			w.Header().Set("X-Event-ID", rand.Text())
		}
		url, source, err := service.Resolve(r.Context(), r.PathValue("code"))
		if err != nil {
			failure(w, err)
			return
		}
		// The destination has already been validated. Preserve its exact escaping.
		w.Header().Set("Location", url)
		w.Header().Set("X-Lookup-Source", source)
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	return observe(mux, logger, registry)
}

// Read exactly one "url" field. Decoding into a struct would also accept
// case-insensitive keys and silently overwrite duplicate fields.
func decodeURL(body io.Reader) (string, bool) {
	d := json.NewDecoder(body)
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	if key, err := d.Token(); err != nil || key != "url" {
		return "", false
	}
	var url string
	if err := d.Decode(&url); err != nil || len(url) == 0 || len(url) > 2048 {
		return "", false
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return "", false
	}
	_, err := d.Token()
	return url, err == io.EOF
}

func asset(contentType string, data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType+"; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		_, _ = w.Write(data)
	}
}

func respond(w http.ResponseWriter, status int, body map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Keep URLs, storage details and credentials out of error responses.
func failure(w http.ResponseWriter, err error) {
	status, detail := http.StatusServiceUnavailable, "Database temporarily unavailable"
	switch {
	case errors.Is(err, linkbus.ErrInvalidURL):
		status, detail = http.StatusUnprocessableEntity, "Enter a valid, permitted HTTP or HTTPS URL."
	case errors.Is(err, linkbus.ErrNotFound):
		status, detail = http.StatusNotFound, "Link not found"
	case errors.Is(err, linkbus.ErrForbidden):
		status, detail = http.StatusForbidden, "Destination is no longer allowed"
	case errors.Is(err, linkbus.ErrCollision):
		detail = "Could not allocate a link code"
	}
	respond(w, status, map[string]string{"detail": detail})
}
