package app

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"selene/internal/benchmark"
	"selene/internal/config"
	"selene/internal/db"
	"selene/internal/gittransport"
	"selene/internal/httpapi"
	"selene/internal/listen"
	"selene/internal/refresh"
	"selene/internal/register"
	"selene/internal/registry"
	"selene/internal/workspace"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run listens on the loopback address and serves /healthz, /readyz,
// /api/v1/security, POST /api/v1/repositories, and POST sync.
// A database that cannot be reached does not stop the process.
// A reachable PostgreSQL major other than 16 does.
// Startup recovery finishes before the listener accepts requests.
func Run(ctx context.Context, getenv func(string) string) error {
	addr := getenv(config.EnvHTTPAddr)
	if addr == "" {
		addr = config.DefaultHTTPAddr
	}
	bind, err := listen.Validate(addr)
	if err != nil {
		return err
	}

	databaseURL := getenv(config.EnvDatabaseURL)
	var pool *pgxpool.Pool
	if databaseURL != "" {
		if err := config.ValidateDatabaseURL(databaseURL); err != nil {
			return err
		}
		opened, openErr := db.OpenPool(ctx, databaseURL)
		if openErr != nil {
			log.Printf("postgresql unavailable")
		} else if err := db.MigratePool(ctx, opened); err != nil {
			opened.Close()
			if isUnavailable(err) {
				log.Printf("postgresql unavailable")
			} else {
				return err
			}
		} else {
			pool = opened
			defer pool.Close()
		}
	}

	registration := &register.Service{
		DataDir: getenv(config.EnvDataDir),
		Lookup:  register.DefaultLookup,
		Pool:    pool,
	}
	syncer := &refresh.Service{
		Root:    ctx,
		DataDir: getenv(config.EnvDataDir),
		Pool:    pool,
		Lookup:  gittransport.DefaultLookup,
	}
	workspaces := &workspace.Service{
		Pool:    pool,
		DataDir: getenv(config.EnvDataDir),
		Root:    ctx,
	}
	if pool != nil {
		if err := syncer.Recover(ctx); err != nil {
			return err
		}
		if err := workspaces.Recover(ctx); err != nil {
			return err
		}
	}
	registrySvc := &registry.Service{Pool: pool}
	bench := &benchmark.Service{Pool: pool, DataDir: getenv(config.EnvDataDir), Root: ctx}
	if pool != nil && bench.DataDir != "" {
		if err := bench.Recover(ctx); err != nil {
			return err
		}
	}
	handler := httpapi.Handler{
		Ready: unavailable, Register: registration, Sync: syncer, Workspaces: workspaces, Registry: registrySvc, Benchmarks: bench,
	}
	if pool != nil {
		registration.Begin = pool.Begin
		handler.Ready = func(c context.Context) error {
			return db.Ready(c, pool)
		}
	}

	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return errors.New("listen failed")
	}
	server := &http.Server{
		Handler:           handler.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		serveErr := server.Serve(ln)
		if errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- nil
			return
		}
		errCh <- serveErr
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		if err == nil {
			return nil
		}
		return errors.New("http server stopped")
	}
}

func unavailable(context.Context) error {
	return errors.New("database unavailable")
}

func isUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return msg == "database unavailable" || msg == "schema unavailable" || strings.HasPrefix(msg, "schema unavailable")
}
