// Package database shares connection setup between the API and schema bootstrap.
package database

import (
	"database/sql"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

func setting(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func Password(name, defaultFile string) (string, error) {
	data, err := os.ReadFile(setting(name, defaultFile))
	if err != nil {
		return "", errors.New("could not read " + name)
	}
	password := strings.TrimSpace(string(data))
	if password == "" || strings.ContainsRune(password, 0) {
		return "", errors.New("invalid password file for " + name)
	}
	return password, nil
}

// Open is lazy. Readiness checks actual access while liveness stays independent.
func Open(admin bool) (*sql.DB, error) {
	user := setting("DATABASE_USER", "url_app")
	variable, file := "DATABASE_PASSWORD_FILE", "/run/secrets/app_password"
	if admin {
		user = setting("DATABASE_ADMIN", "postgres")
		variable, file = "DATABASE_ADMIN_PASSWORD_FILE", "/run/secrets/postgres_password"
	}
	password, err := Password(variable, file)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, password),
		Host: net.JoinHostPort(setting("DATABASE_HOST", "postgres"), setting("DATABASE_PORT", "5432")),
		Path: "/" + setting("DATABASE_NAME", "url_shortener")}
	query := url.Values{}
	query.Set("sslmode", setting("DATABASE_SSLMODE", "verify-full"))
	query.Set("connect_timeout", "2")
	query.Set("application_name", "go-url-shortener")
	query.Set("options", "-c statement_timeout=2000")
	u.RawQuery = query.Encode()
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		return nil, errors.New("invalid database configuration")
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}
