package dblock

import (
	"context"
	"os"
	"testing"
	"time"

	"selene/internal/config"
	"selene/internal/db"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSharedUnlockLetsExclusiveAcquire(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := LockShared(ctx, conn, CheckoutClass, "repo-shared"); err != nil {
		t.Fatal(err)
	}
	if err := UnlockShared(ctx, conn, CheckoutClass, "repo-shared"); err != nil {
		t.Fatal(err)
	}
	n, err := AdvisoryCount(ctx, conn)
	if err != nil || n != 0 {
		t.Fatalf("locks=%d err=%v", n, err)
	}
	Release(conn)
	other, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer Release(other)
	ok, err := TryExclusive(ctx, other, CheckoutClass, "repo-shared")
	if err != nil || !ok {
		t.Fatalf("exclusive after shared release ok=%v err=%v", ok, err)
	}
	if err := UnlockExclusive(ctx, other, CheckoutClass, "repo-shared"); err != nil {
		t.Fatal(err)
	}
}

func TestCancelWhileWaitingDoesNotKeepLock(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	holder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = UnlockExclusive(context.Background(), holder, CheckoutClass, "repo-wait")
		Release(holder)
	}()
	if err := LockExclusive(ctx, holder, CheckoutClass, "repo-wait"); err != nil {
		t.Fatal(err)
	}
	waiter, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	err = LockShared(waitCtx, waiter, CheckoutClass, "repo-wait")
	cancel()
	if err == nil {
		t.Fatal("shared lock acquired while exclusive was held")
	}
	n, countErr := AdvisoryCount(context.Background(), waiter)
	Release(waiter)
	if countErr != nil || n != 0 {
		fresh, freshErr := pool.Acquire(context.Background())
		if freshErr != nil {
			t.Fatal(freshErr)
		}
		defer Release(fresh)
		again, againErr := AdvisoryCount(context.Background(), fresh)
		if againErr != nil || again != 0 {
			t.Fatalf("cancelled waiter left locks=%d countErr=%v fresh=%d freshErr=%v", n, countErr, again, againErr)
		}
		return
	}
	again, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer Release(again)
	ok, err := TryExclusive(ctx, again, SyncClass, "repo-wait")
	if err != nil || !ok {
		t.Fatalf("sync lock ok=%v err=%v", ok, err)
	}
	_ = UnlockExclusive(ctx, again, SyncClass, "repo-wait")
}

func TestTwoSharedLocksBlockExclusiveUntilBothRelease(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = UnlockShared(context.Background(), first, CheckoutClass, "repo-many")
		_ = UnlockShared(context.Background(), second, CheckoutClass, "repo-many")
		Release(first)
		Release(second)
	}()
	if err := LockShared(ctx, first, CheckoutClass, "repo-many"); err != nil {
		t.Fatal(err)
	}
	if err := LockShared(ctx, second, CheckoutClass, "repo-many"); err != nil {
		t.Fatal(err)
	}
	probe, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer Release(probe)
	ok, err := TryExclusive(ctx, probe, CheckoutClass, "repo-many")
	if err != nil || ok {
		t.Fatalf("exclusive while two shared locks ok=%v err=%v", ok, err)
	}
	if err := UnlockShared(ctx, first, CheckoutClass, "repo-many"); err != nil {
		t.Fatal(err)
	}
	ok, err = TryExclusive(ctx, probe, CheckoutClass, "repo-many")
	if err != nil || ok {
		t.Fatalf("exclusive while one shared lock remains ok=%v err=%v", ok, err)
	}
	if err := UnlockShared(ctx, second, CheckoutClass, "repo-many"); err != nil {
		t.Fatal(err)
	}
	ok, err = TryExclusive(ctx, probe, CheckoutClass, "repo-many")
	if err != nil || !ok {
		t.Fatalf("exclusive after both releases ok=%v err=%v", ok, err)
	}
	if err := UnlockExclusive(ctx, probe, CheckoutClass, "repo-many"); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*pgxpool.Conn{first, second, probe} {
		n, err := AdvisoryCount(ctx, conn)
		if err != nil || n != 0 {
			t.Fatalf("locks=%d err=%v", n, err)
		}
	}
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("SELENE_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("SELENE_TEST_DATABASE_URL is not set")
	}
	if err := config.ValidateDatabaseURL(raw); err != nil {
		t.Fatal(err)
	}
	pool, err := db.OpenPool(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
