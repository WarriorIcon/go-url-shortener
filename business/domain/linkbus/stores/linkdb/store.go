// Package linkdb adapts PostgreSQL to the link service's storage contract.
package linkdb

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/WarriorIcon/go-url-shortener/business/domain/linkbus"
	"github.com/WarriorIcon/go-url-shortener/internal/database"
)

type Store struct{ DB *sql.DB }

func (s Store) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return database.CheckLinks(ctx, s.DB, "")
}

func (s Store) Create(ctx context.Context, code, destination string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	result, err := s.DB.ExecContext(ctx,
		"INSERT INTO public.links (code, url) VALUES ($1, $2) ON CONFLICT (code) DO NOTHING", code, destination)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return linkbus.ErrCollision
	}
	return nil
}

func (s Store) Lookup(ctx context.Context, code string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var destination string
	err := s.DB.QueryRowContext(ctx, "SELECT url FROM public.links WHERE code = $1", code).Scan(&destination)
	if errors.Is(err, sql.ErrNoRows) {
		return "", linkbus.ErrNotFound
	}
	return destination, err
}
