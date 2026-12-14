package database

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
)

//go:embed links.sql
var linksSQL string

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// CheckLinks verifies the contract shared by the migrator and the API.
// An empty role checks the connected user. The probe never creates a link.
func CheckLinks(ctx context.Context, db queryer, role string) error {
	var columns, key, access, writable bool
	err := db.QueryRowContext(ctx, linksSQL, role).Scan(&columns, &key, &access, &writable)
	switch {
	case err != nil:
		return errors.New("cannot inspect public.links and its grants")
	case !columns:
		return errors.New("incompatible public.links columns: expected code varchar(12), url text and created_at timestamptz with a default, all non-null")
	case !key:
		return errors.New("incompatible public.links key: expected a non-deferrable primary key on code")
	case !access:
		return errors.New("application role needs schema USAGE and SELECT and INSERT on public.links")
	case !writable:
		return errors.New("database connection is read-only")
	}
	return nil
}
