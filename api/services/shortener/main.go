// Command shortener serves the URL form, API, probes and Prometheus metrics.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/WarriorIcon/go-url-shortener/app"
	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus/stores/linkcache"
	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus/stores/linkdb"
	"github.com/WarriorIcon/go-url-shortener/internal/database"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 3 * time.Second}
		res, err := client.Get("http://127.0.0.1:8080/readyz")
		if err != nil || res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		res.Body.Close()
		return
	}
	host, _ := os.Hostname()
	registry := prometheus.NewRegistry()
	output := stdoutLogs(registry)
	log := slog.New(slog.NewJSONHandler(output, nil)).With("service", "shortener", "revision", setting("APP_REVISION", "local"), "pod", setting("POD_NAME", host))
	err := run(log, registry)
	if err != nil {
		log.Error("service_failed", "error", err)
	}
	output.drain(time.Second)
	if err != nil {
		os.Exit(1)
	}
}

func run(log *slog.Logger, registry *prometheus.Registry) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	db, err := database.Open(false)
	if err != nil {
		return err
	}
	defer db.Close()
	var cache linkbus.Cache
	if cfg.cacheEnabled {
		client := linkcache.New(cfg.cacheAddress, cfg.cacheTTL)
		defer client.Close()
		cache = client
	}
	svc := linkbus.New(linkdb.Store{DB: db}, cache, cfg.policy, newObserver(log, registry))
	srv := &http.Server{
		Addr: ":8080", Handler: app.New(svc, log, registry),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	log.Info("startup", "cache_enabled", cfg.cacheEnabled, "destination_policy", svc.Policy())
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
		log.Info("shutdown_started")
		drain, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			return err
		}
		if err := <-errs; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		log.Info("shutdown_complete")
		return nil
	}
}

type observer struct {
	log   *slog.Logger
	cache *prometheus.CounterVec
	reads prometheus.Counter
}

func newObserver(log *slog.Logger, registry *prometheus.Registry) observer {
	o := observer{log: log,
		cache: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "url_shortener_cache_lookups_total", Help: "Cache lookup outcomes."}, []string{"outcome"}),
		reads: prometheus.NewCounter(prometheus.CounterOpts{Name: "url_shortener_db_reads_total", Help: "Redirect lookups attempted against PostgreSQL."}),
	}
	registry.MustRegister(o.cache, o.reads)
	return o
}
func (o observer) CacheLookup(outcome string) { o.cache.WithLabelValues(outcome).Inc() }
func (o observer) DatabaseRead()              { o.reads.Inc() }
func (o observer) CacheWriteFailed(ctx context.Context) {
	o.log.Warn("cache_write_failed", "request_id", linkbus.RequestID(ctx))
}
