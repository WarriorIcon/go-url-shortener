package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/WarriorIcon/go-url-shortener/app"
	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
)

const (
	code = "a1b2c3d4e5f6"
	url  = "https://example.invalid/a%20b?q=do-not-log&n=1#section"
)

type service struct {
	policy, source, created string
	err                     error
}

func (s *service) Ready(context.Context) error { return s.err }
func (s *service) Policy() string              { return s.policy }

func (s *service) Create(_ context.Context, destination string) (string, error) {
	s.created = destination
	return code, s.err
}

func (s *service) Resolve(_ context.Context, key string) (string, string, error) {
	if key != code {
		return "", "", linkbus.ErrNotFound
	}
	return url, s.source, s.err
}

func newServer(s *service, logs io.Writer) http.Handler {
	logger := slog.New(slog.NewJSONHandler(logs, nil)).With("revision", "v1", "pod", "test-1")
	return app.New(s, logger, prometheus.NewRegistry())
}

func request(handler http.Handler, method, path, body, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("X-Request-ID", id)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func readJSON(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]string {
	t.Helper()
	if w.Code != status || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected HTTP %d JSON, got %d %s", status, w.Code, w.Body)
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if status >= 400 && body["detail"] == "" {
		t.Fatalf("missing error detail in %s", w.Body)
	}
	return body
}

func TestCreateAndResolve(t *testing.T) {
	s := &service{}
	h := newServer(s, io.Discard)
	w := request(h, "POST", "/links", `{"url":"`+url+`"}`, "")
	want := map[string]string{"code": code, "url": url, "redirect_path": "/r/" + code}
	if got := readJSON(t, w, 201); !maps.Equal(got, want) || s.created != url {
		t.Fatalf("returned %v and stored %q", got, s.created)
	}
	for _, source := range []string{"postgres", "redis"} {
		s.source = source
		w = request(h, "GET", want["redirect_path"], "", "")
		if w.Code != 307 || w.Header().Get("Location") != url || w.Header().Get("X-Lookup-Source") != source {
			t.Fatalf("unexpected redirect %d %v", w.Code, w.Header())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Error("a client could reuse a redirect after a policy change")
		}
	}
}

func TestRequestShapeAndSize(t *testing.T) {
	atLimit := url + strings.Repeat("a", 2048-len(url))
	h := newServer(&service{}, io.Discard)
	readJSON(t, request(h, "POST", "/links", `{"url":"`+atLimit+`"}`, ""), 201)
	for _, bad := range []string{
		"", `{}`, `null`, `["x"]`, `{"url":null}`, `{"url":true}`, `{"url":42}`, `{"url":""}`,
		`{"URL":"x"}`, `{"url":"x","extra":1}`, `{"url":"x","url":"y"}`, `{"url":"x",}`,
		`{"url":"x"`, `{"url":"x"} trailing`, `{"url":"x"}{}`, `{"url":"` + atLimit + `a"}`,
		`{"url":"x"}` + strings.Repeat(" ", 16<<10),
	} {
		s := &service{}
		readJSON(t, request(newServer(s, io.Discard), "POST", "/links", bad, ""), 422)
		if s.created != "" {
			t.Errorf("invalid JSON reached the service with %q", s.created)
		}
	}
}

func TestDomainErrors(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		err          error
		status       int
	}{
		{"POST", "/links", linkbus.ErrInvalidURL, 422},
		{"POST", "/links", linkbus.ErrCollision, 503},
		{"POST", "/links", linkbus.ErrUnavailable, 503},
		{"GET", "/r/" + code, linkbus.ErrNotFound, 404},
		{"GET", "/r/" + code, linkbus.ErrForbidden, 403},
		{"GET", "/r/" + code, linkbus.ErrUnavailable, 503},
	} {
		t.Run(fmt.Sprintf("%s-%d-%v", tc.method, tc.status, tc.err), func(t *testing.T) {
			s := &service{err: fmt.Errorf("private data: %w", tc.err), source: "redis"}
			h := newServer(s, io.Discard)
			w := request(h, tc.method, tc.path, `{"url":"`+url+`"}`, "")
			readJSON(t, w, tc.status)
			if w.Header().Get("Location") != "" || w.Header().Get("X-Lookup-Source") != "" ||
				strings.Contains(w.Body.String(), "private data") {
				t.Errorf("error disclosed redirect or internal details: %v %s", w.Header(), w.Body)
			}
		})
	}
}

func TestDatabaseFailureLeavesUIAndLivenessAvailable(t *testing.T) {
	s := &service{err: linkbus.ErrUnavailable}
	h := newServer(s, io.Discard)
	readJSON(t, request(h, "GET", "/readyz", "", ""), 503)
	readJSON(t, request(h, "GET", "/livez", "", ""), 200)
	for path, marker := range map[string]string{
		"/":               `id="shorten-form"`,
		"/static/app.js":  `fetch("/links"`,
		"/static/app.css": ":root",
	} {
		w := request(h, "GET", path, "", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), marker) {
			t.Errorf("missing %q from %s, HTTP %d", marker, path, w.Code)
		}
	}
	for _, policy := range []string{"any-http", "allowlist"} {
		s.policy = policy
		got := readJSON(t, request(h, "GET", "/ui-config", "", ""), 200)
		if !maps.Equal(got, map[string]string{"destination_policy": policy}) {
			t.Errorf("unexpected UI configuration: %v", got)
		}
	}
	s.err = nil
	readJSON(t, request(h, "GET", "/readyz", "", ""), 200)
}

func TestRequestIDsLogsAndMetrics(t *testing.T) {
	var logs bytes.Buffer
	h := newServer(&service{source: "postgres"}, &logs)
	w := request(h, "POST", "/links", `{"url":"`+url+`"}`, "client-42")
	if got := w.Header().Get("X-Request-ID"); got != "client-42" {
		t.Fatalf("request ID was %q", got)
	}
	w = request(h, "GET", "/r/"+code+"?q=do-not-log", "", "invalid id")
	replacement := w.Header().Get("X-Request-ID")
	if replacement == "" || replacement == "invalid id" {
		t.Fatal("invalid ID was not replaced")
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected one pair of start/finish events per request, got %q", logs.String())
	}
	for i, line := range lines {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatal(err)
		}
		id := []string{"client-42", replacement}[i/2]
		event := []string{"request_started", "request_completed"}[i%2]
		if fields["msg"] != event || fields["request_id"] != id || fields["revision"] != "v1" || fields["pod"] != "test-1" {
			t.Errorf("missing correlation data in %s", line)
		}
	}
	request(h, "MADEUP", "/anything", "", "")
	metrics := request(h, "GET", "/metrics", "", "").Body.String()
	for _, expected := range []string{
		`url_shortener_http_requests_total{method="GET",route="/r/{code}",status="307"} 1`,
		`url_shortener_http_duration_seconds_count{route="/r/{code}"} 1`,
		`url_shortener_http_requests_total{method="POST",route="/links",status="201"} 1`,
	} {
		if !strings.Contains(metrics, expected) {
			t.Errorf("missing metric %q", expected)
		}
	}
	for _, private := range []string{"do-not-log", "example.invalid", "invalid id", code, "MADEUP"} {
		if strings.Contains(logs.String(), private) || strings.Contains(metrics, private) {
			t.Errorf("found unbounded value %q in telemetry", private)
		}
	}
}

func TestRedirectEvents(t *testing.T) {
	var logs bytes.Buffer
	svc := &service{source: "postgres"}
	h := newServer(svc, &logs)
	checkCounts := func(want3, want4, want5 int) {
		t.Helper()
		metrics := request(h, "GET", "/metrics", "", "").Body.String()
		for i, want := range []int{want3, want4, want5} {
			line := fmt.Sprintf("redirect_requests_total{status_class=\"%dxx\"} %d\n", 3+i, want)
			if !strings.Contains(metrics, line) {
				t.Errorf("missing %s", line)
			}
		}
	}
	checkCounts(0, 0, 0)
	// Liveness, scrapes, unmatched routes and HEAD do not create redirect events.
	for _, tc := range [][2]string{{"GET", "/livez"}, {"GET", "/readyz"}, {"GET", "/other"}, {"HEAD", "/r/" + code}, {"POST", "/r/" + code}} {
		if id := request(h, tc[0], tc[1], "", "shared").Header().Get("X-Event-ID"); id != "" {
			t.Errorf("%v returned an event ID", tc)
		}
	}
	if strings.Contains(logs.String(), "event_id") {
		t.Fatal("non-redirect event emitted")
	}
	checkCounts(0, 0, 0)

	seen := map[string]bool{}
	for _, tc := range []struct {
		err    error
		status int
		reason string
	}{
		{nil, 307, "redirect"}, {nil, 307, "redirect"},
		{linkbus.ErrForbidden, 403, "destination_forbidden"},
		{linkbus.ErrNotFound, 404, "not_found"},
		{linkbus.ErrUnavailable, 503, "db_lookup_failed"},
	} {
		logs.Reset()
		svc.err = tc.err
		r := httptest.NewRequest("GET", "/r/"+code+"?secret=private-value", nil)
		r.Header.Set("X-Request-ID", "shared")
		r.Header.Set("X-Event-ID", "caller-value")
		r.Header.Set("X-Project-ID", "untrusted")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		id := w.Result().Header.Get("X-Event-ID")
		if w.Code != tc.status || id == "" || id == "caller-value" || id == "shared" || seen[id] {
			t.Fatalf("unexpected status or event identity: %d %q", w.Code, id)
		}
		seen[id] = true
		for _, forbidden := range []string{code, "private-value", "untrusted", "caller-value", "example.invalid"} {
			if strings.Contains(logs.String(), forbidden) {
				t.Errorf("private data in log: %s", forbidden)
			}
		}
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		if len(lines) != 2 || strings.Contains(lines[0], "event_id") {
			t.Fatalf("unexpected events: %v", lines)
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(lines[1]), &event); err != nil {
			t.Fatal(err)
		}
		if event["msg"] != "request_completed" || event["event_id"] != id || event["request_id"] != "shared" ||
			event["route"] != "/r/{code}" || event["method"] != "GET" || event["reason"] != tc.reason ||
			event["status"] != float64(tc.status) || event["duration_ms"] == nil || event["time"] == nil {
			t.Errorf("unexpected completion: %v", event)
		}
	}
	checkCounts(2, 2, 1)
}
