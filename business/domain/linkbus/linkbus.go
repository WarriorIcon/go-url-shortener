package linkbus

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"regexp"
)

var (
	ErrInvalidURL  = errors.New("invalid or disallowed destination")
	ErrNotFound    = errors.New("link not found")
	ErrForbidden   = errors.New("destination no longer allowed")
	ErrUnavailable = errors.New("storage unavailable")
	ErrCollision   = errors.New("could not allocate a unique code")
	validCode      = regexp.MustCompile("^[A-Za-z0-9_-]{12}$")
)

// Store.Create returns ErrCollision only when the generated code already exists.
type Store interface {
	Ready(context.Context) error
	Create(ctx context.Context, code, destination string) error
	Lookup(ctx context.Context, code string) (string, error)
}

type Cache interface {
	Get(ctx context.Context, code string) (destination string, found bool, err error)
	Set(ctx context.Context, code, destination string) error
}

type Observer interface {
	CacheLookup(outcome string)
	CacheWriteFailed(context.Context)
	DatabaseRead()
}

type requestIDKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

type Service struct {
	store  Store
	cache  Cache
	policy Policy
	events Observer
}

// New accepts a nil cache for deployments that use PostgreSQL alone.
func New(store Store, cache Cache, policy Policy, events Observer) *Service {
	return &Service{store: store, cache: cache, policy: policy, events: events}
}

func (s *Service) Policy() string {
	if s.policy.anyHTTP {
		return "any-http"
	}
	return "allowlist"
}

func (s *Service) Ready(ctx context.Context) error {
	if s.store.Ready(ctx) != nil {
		return ErrUnavailable
	}
	return nil
}

// Nine bytes encode to twelve URL-safe characters without padding.
func encodeCode(entropy [9]byte) string {
	return base64.RawURLEncoding.EncodeToString(entropy[:])
}

func (s *Service) Create(ctx context.Context, raw string) (string, error) {
	if !s.policy.allows(raw) {
		return "", ErrInvalidURL
	}
	for range 3 {
		var entropy [9]byte
		rand.Read(entropy[:])
		code := encodeCode(entropy)
		err := s.store.Create(ctx, code, raw)
		if err == nil {
			return code, nil
		}
		if !errors.Is(err, ErrCollision) {
			return "", ErrUnavailable
		}
	}
	return "", ErrCollision
}

func (s *Service) Resolve(ctx context.Context, code string) (string, string, error) {
	if !validCode.MatchString(code) {
		return "", "", ErrNotFound
	}
	var raw string
	var found, refill bool
	if s.cache != nil {
		var err error
		raw, found, err = s.cache.Get(ctx, code)
		switch {
		case err != nil:
			// Skip a second wait on a cache that's already unavailable.
			found = false
			s.events.CacheLookup("unavailable")
		case found:
			s.events.CacheLookup("hit")
		default:
			refill = true
			s.events.CacheLookup("miss")
		}
	}
	source := "redis"
	if !found {
		source = "postgres"
		s.events.DatabaseRead()
		var err error
		raw, err = s.store.Lookup(ctx, code)
		if errors.Is(err, ErrNotFound) {
			return "", "", ErrNotFound
		}
		if err != nil {
			return "", "", ErrUnavailable
		}
	}
	// The policy may have changed since the URL was created or cached.
	if !s.policy.allows(raw) {
		return "", "", ErrForbidden
	}
	if refill && s.cache.Set(ctx, code, raw) != nil {
		s.events.CacheWriteFailed(ctx)
	}
	return raw, source, nil
}
