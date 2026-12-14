package main

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
	"github.com/prometheus/client_golang/prometheus"
)

func TestConfiguration(t *testing.T) {
	for _, key := range []string{"ALLOW_ANY_HTTP_DESTINATION", "ALLOWED_ORIGINS", "CACHE_ENABLED", "CACHE_TTL_SECONDS", "REDIS_ADDR"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := loadConfig()
	if err != nil || cfg.cacheEnabled || linkbus.New(nil, nil, cfg.policy, nil).Policy() != "allowlist" {
		t.Fatal("unexpected defaults", err)
	}
	t.Setenv("CACHE_ENABLED", "TRUE")
	for raw, want := range map[string]string{"True": "any-http", "false": "allowlist", "TRUE": "any-http"} {
		t.Setenv("ALLOW_ANY_HTTP_DESTINATION", raw)
		cfg, err := loadConfig()
		if err != nil || !cfg.cacheEnabled || cfg.cacheTTL != 60*time.Second || linkbus.New(nil, nil, cfg.policy, nil).Policy() != want {
			t.Fatal(raw, err)
		}
	}
	for key, raw := range map[string]string{"ALLOW_ANY_HTTP_DESTINATION": "typo", "CACHE_ENABLED": "1", "CACHE_TTL_SECONDS": "0", "REDIS_ADDR": "redis", "ALLOWED_ORIGINS": "https://example.com/path"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, raw)
			if _, err := loadConfig(); err == nil {
				t.Fatal("expected config error")
			}
		})
	}
}

func TestObserver(t *testing.T) {
	var output bytes.Buffer
	reg := prometheus.NewRegistry()
	o := newObserver(slog.New(slog.NewJSONHandler(&output, nil)), reg)
	o.CacheWriteFailed(linkbus.WithRequestID(t.Context(), "example-request"))
	if !strings.Contains(output.String(), "cache_write_failed") || !strings.Contains(output.String(), "example-request") {
		t.Fatal(output.String())
	}
	o.CacheLookup("unavailable")
	o.DatabaseRead()
	metrics, err := reg.Gather()
	if err != nil || len(metrics) != 2 || metrics[0].GetName() != "url_shortener_cache_lookups_total" || metrics[0].Metric[0].Label[0].GetName() != "outcome" || metrics[1].GetName() != "url_shortener_db_reads_total" {
		t.Fatal(metrics, err)
	}
}
