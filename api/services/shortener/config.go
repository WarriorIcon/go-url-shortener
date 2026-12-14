package main

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
)

type config struct {
	policy       linkbus.Policy
	cacheEnabled bool
	cacheAddress string
	cacheTTL     time.Duration
}

func setting(name, defaultValue string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return defaultValue
}

func flag(name string, fallback bool) (bool, error) {
	switch strings.ToLower(setting(name, strconv.FormatBool(fallback))) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New(name + " must be true or false")
	}
}

func loadConfig() (config, error) {
	var cfg config
	anyHTTP, err := flag("ALLOW_ANY_HTTP_DESTINATION", false)
	if err != nil {
		return cfg, err
	}
	origins := strings.Split(setting("ALLOWED_ORIGINS", "https://example.com,http://localhost:8081"), ",")
	cfg.policy, err = linkbus.NewPolicy(anyHTTP, origins)
	if err != nil {
		return cfg, errors.New("invalid ALLOWED_ORIGINS")
	}
	cfg.cacheEnabled, err = flag("CACHE_ENABLED", false)
	if err != nil || !cfg.cacheEnabled {
		return cfg, err
	}
	ttl, err := strconv.Atoi(setting("CACHE_TTL_SECONDS", "60"))
	if err != nil || ttl < 1 || ttl > 86400 {
		return cfg, errors.New("CACHE_TTL_SECONDS must be between 1 and 86400")
	}
	cfg.cacheTTL = time.Duration(ttl) * time.Second
	cfg.cacheAddress = setting("REDIS_ADDR", "redis:6379")
	host, port, err := net.SplitHostPort(cfg.cacheAddress)
	n, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || n < 1 || n > 65535 {
		return cfg, errors.New("invalid REDIS_ADDR")
	}
	return cfg, nil
}
