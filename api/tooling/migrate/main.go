// Command migrate prepares a fresh database and grants the runtime role only
// the permissions it needs. Existing logins and data are preserved.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"time"

	"github.com/WarriorIcon/go-url-shortener/internal/database"
	"github.com/lib/pq"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
	log.Print("schema ready")
}

func run() error {
	db, err := database.Open(true)
	if err != nil {
		return err
	}
	defer db.Close()
	password, err := database.Password("DATABASE_PASSWORD_FILE", "/run/secrets/app_password")
	if err != nil {
		return err
	}
	user := os.Getenv("DATABASE_USER")
	if user == "" {
		user = "url_app"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot start database bootstrap")
	}
	defer tx.Rollback()
	if err := prepare(ctx, tx, user, password); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("cannot commit database bootstrap")
	}
	return nil
}

func prepare(ctx context.Context, tx *sql.Tx, user, password string) error {
	var exists bool
	var name string
	err := tx.QueryRowContext(ctx, "SELECT current_database(), EXISTS (SELECT 1 FROM pg_roles WHERE rolname=$1)", user).Scan(&name, &exists)
	if err != nil {
		return errors.New("cannot inspect database roles")
	}
	role := pq.QuoteIdentifier(user)
	if !exists {
		// PostgreSQL utility statements cannot bind $1. Never log the SQL.
		stmt := "CREATE ROLE " + role + " LOGIN PASSWORD " + pq.QuoteLiteral(password)
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return errors.New("cannot create application role")
		}
	}
	for _, stmt := range []string{
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
		"CREATE TABLE IF NOT EXISTS public.links (" +
			"code varchar(12) PRIMARY KEY, " +
			"url text NOT NULL CHECK (length(url) BETWEEN 1 AND 2048), " +
			"created_at timestamptz NOT NULL DEFAULT now())",
		"GRANT CONNECT ON DATABASE " + pq.QuoteIdentifier(name) + " TO " + role,
		"GRANT USAGE ON SCHEMA public TO " + role,
		"GRANT SELECT, INSERT ON public.links TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return errors.New("cannot prepare links table and privileges")
		}
	}
	// IF NOT EXISTS can also succeed for an unrelated table. Reject it
	// before committing the role or grants so the whole transaction rolls back.
	return database.CheckLinks(ctx, tx, user)
}
