// Package linkcache stores expiring redirects. PostgreSQL owns all durable data.
package linkcache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const timeout = 200 * time.Millisecond

type Cache struct {
	client *redis.Client
	ttl    time.Duration
}

func New(address string, ttl time.Duration) *Cache {
	client := redis.NewClient(&redis.Options{
		Addr: address, Protocol: 2, MaxRetries: -1, DialerRetries: 1,
		PoolSize: 16, PoolTimeout: timeout, ContextTimeoutEnabled: true,
		DialTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout,
		DisableIdentity: true,
	})
	return &Cache{client: client, ttl: ttl}
}

func (c *Cache) Close() error { return c.client.Close() }

func (c *Cache) Get(ctx context.Context, code string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, err := c.client.Get(ctx, "link:"+code).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return value, err == nil, err
}

func (c *Cache) Set(ctx context.Context, code, destination string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.client.Set(ctx, "link:"+code, destination, c.ttl).Err()
}
