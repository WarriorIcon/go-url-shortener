package app

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
)

var requestID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

type response struct {
	http.ResponseWriter
	status int
}

func (w *response) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func observe(next http.Handler, logger *slog.Logger, registry *prometheus.Registry) http.Handler {
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "url_shortener_http_requests_total",
		Help: "Completed HTTP requests.",
	}, []string{"method", "route", "status"})
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "url_shortener_http_duration_seconds",
		Help: "HTTP response duration in seconds.",
	}, []string{"route"})
	redirects := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "redirect_requests_total",
		Help: "Completed GET requests to the redirect handler by response class.",
	}, []string{"status_class"})
	// An idle replica must expose all three series before the first scrape.
	for _, class := range []string{"3xx", "4xx", "5xx"} {
		redirects.WithLabelValues(class)
	}
	registry.MustRegister(requests, duration, redirects)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if !requestID.MatchString(id) {
			id = rand.Text()
		}
		w.Header().Set("X-Request-ID", id)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		r = r.WithContext(linkbus.WithRequestID(r.Context(), id))

		// Never label metrics with arbitrary client input or individual short codes.
		method := r.Method
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodPost:
		default:
			method = "OTHER"
		}
		start := time.Now()
		logger.Info("request_started", "request_id", id, "method", method)
		out := &response{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(out, r)
		elapsed := time.Since(start).Seconds()
		_, route, matched := strings.Cut(r.Pattern, " ")
		if !matched {
			route = "unmatched"
		}
		requests.WithLabelValues(method, route, strconv.Itoa(out.status)).Inc()
		duration.WithLabelValues(route).Observe(elapsed)
		fields := []any{"request_id", id, "method", method,
			"route", route, "status", out.status, "duration_ms", elapsed * 1000}
		if method == http.MethodGet && route == redirectRoute {
			redirects.WithLabelValues(strconv.Itoa(out.status/100) + "xx").Inc()
			fields = append(fields, "event_id", out.Header().Get("X-Event-ID"),
				"reason", redirectReason(out.status))
		}
		logger.Info("request_completed", fields...)
	})
}

// Never include raw errors, codes or destinations in telemetry.
func redirectReason(status int) string {
	switch status {
	case http.StatusTemporaryRedirect:
		return "redirect"
	case http.StatusForbidden:
		return "destination_forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusServiceUnavailable:
		return "db_lookup_failed"
	default:
		return "unexpected_status"
	}
}
