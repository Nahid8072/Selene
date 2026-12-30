package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"selene/internal/config"
	"selene/internal/dbver"

	_ "embed"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const ExpectedSchemaVersion = 1

//go:embed migrations/001_initial.sql
var migrationSQL string

// RowPinger is the database surface used by readiness.
type RowPinger interface {
	Ping(context.Context) error
	QueryRow(context.Context, string, ...any) pgx.Row
}

// OpenPool connects only after the URL host is accepted.
// Returned errors never include the URL.
func OpenPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	if err := config.ValidateDatabaseURL(databaseURL); err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("database url is invalid")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("database unavailable")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, errors.New("database unavailable")
	}
	return pool, nil
}

// Migrate applies the Milestone 1 schema to a database named selene.
// A reachable server whose major version is not 16 is refused before any migration statement.
func Migrate(ctx context.Context, conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := refuseOtherMajor(ctx, conn); err != nil {
		return err
	}
	var name string
	if err := conn.QueryRow(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		return errors.New("database unavailable")
	}
	if name != "selene" {
		return errors.New("refusing to migrate a database that is not selene")
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(160001)`); err != nil {
		return errors.New("database unavailable")
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(160001)`)
	}()
	present, err := schemaVersionPresent(ctx, conn)
	if err != nil {
		return err
	}
	if present {
		return requireSchemaVersion(ctx, conn)
	}
	if _, err := conn.PgConn().Exec(ctx, migrationSQL).ReadAll(); err != nil {
		_, _ = conn.PgConn().Exec(ctx, `ROLLBACK`).ReadAll()
		return safeMigrationErr(err)
	}
	return requireSchemaVersion(ctx, conn)
}

func schemaVersionPresent(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var present bool
	err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_proc p
			JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'selene' AND p.proname = 'schema_version'
		)`).Scan(&present)
	if err != nil {
		return false, errors.New("database unavailable")
	}
	return present, nil
}

// MigratePool applies the schema using one connection from the pool.
func MigratePool(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return errors.New("database unavailable")
	}
	defer conn.Release()
	return Migrate(ctx, conn.Conn())
}

// Ready pings PostgreSQL and requires major version 16 at schema version 1.
func Ready(ctx context.Context, q RowPinger) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := q.Ping(ctx); err != nil {
		return errors.New("database unavailable")
	}
	if err := refuseOtherMajor(ctx, q); err != nil {
		return err
	}
	return requireSchemaVersion(ctx, q)
}

func refuseOtherMajor(ctx context.Context, q RowPinger) error {
	var versionNum int
	if err := q.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&versionNum); err != nil {
		return errors.New("database unavailable")
	}
	return dbver.Accept(versionNum)
}

func requireSchemaVersion(ctx context.Context, q RowPinger) error {
	var version int
	if err := q.QueryRow(ctx, `SELECT selene.schema_version()`).Scan(&version); err != nil {
		return errors.New("schema unavailable")
	}
	if version != ExpectedSchemaVersion {
		return fmt.Errorf("schema version %d is refused", version)
	}
	return nil
}

func safeMigrationErr(err error) error {
	msg := err.Error()
	lower := strings.ToLower(msg)
	if strings.Contains(msg, "://") || strings.Contains(lower, "password") {
		return errors.New("schema migration failed")
	}
	return fmt.Errorf("schema migration failed: %s", msg)
}
