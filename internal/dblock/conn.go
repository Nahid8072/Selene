package dblock

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	SyncClass      = 160002
	CheckoutClass  = 160004
	WorkspaceClass = 160003
)

func TryExclusive(ctx context.Context, conn *pgxpool.Conn, class int, key string) (bool, error) {
	var ok bool
	err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, hashtext($2))", class, key).Scan(&ok)
	return ok, err
}

func LockExclusive(ctx context.Context, conn *pgxpool.Conn, class int, key string) error {
	_, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1, hashtext($2))", class, key)
	return err
}

func UnlockExclusive(ctx context.Context, conn *pgxpool.Conn, class int, key string) error {
	var ok bool
	err := conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1, hashtext($2))", class, key).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errNotHeld
	}
	return nil
}

func LockShared(ctx context.Context, conn *pgxpool.Conn, class int, key string) error {
	_, err := conn.Exec(ctx, "SELECT pg_advisory_lock_shared($1, hashtext($2))", class, key)
	return err
}

func UnlockShared(ctx context.Context, conn *pgxpool.Conn, class int, key string) error {
	var ok bool
	err := conn.QueryRow(ctx, "SELECT pg_advisory_unlock_shared($1, hashtext($2))", class, key).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errNotHeld
	}
	return nil
}

func AdvisoryCount(ctx context.Context, conn *pgxpool.Conn) (int, error) {
	var n int
	err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory'`).Scan(&n)
	return n, err
}

// Release returns the connection to the pool only when this session holds no advisory lock.
// Otherwise the connection is closed and not reused.
func Release(conn *pgxpool.Conn) {
	if conn == nil {
		return
	}
	n, err := AdvisoryCount(context.Background(), conn)
	if err != nil || n != 0 {
		raw := conn.Hijack()
		_ = raw.Close(context.Background())
		return
	}
	conn.Release()
}

type notHeld struct{}

func (notHeld) Error() string { return "advisory lock not held" }

var errNotHeld notHeld
