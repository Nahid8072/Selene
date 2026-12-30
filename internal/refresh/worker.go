package refresh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"

	"selene/internal/dblock"
	"selene/internal/gittransport"
	"selene/internal/remoteurl"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	NotFound               = "not_found"
	SyncInProgress         = "sync_in_progress"
	StoragePathUnavailable = "storage_path_unavailable"
	PathRejected           = "path_rejected"
	NotPersisted           = "not_persisted"
	PageOutOfRange         = "page_out_of_range"
	UpstreamUnavailable    = gittransport.UpstreamUnavailable
	GitTimeout             = gittransport.GitTimeout
	Interrupted            = "interrupted"
	lockClass              = 160002
)

// Error is a stable code. StatusCode is the HTTP status when the failure
// happens before the 202 response. Worker failures are stored on the operation.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func (e *Error) StatusCode() int {
	if e == nil || e.Status == 0 {
		return http.StatusBadRequest
	}
	return e.Status
}

func fail(code string) *Error {
	status := http.StatusBadRequest
	switch code {
	case NotFound:
		status = http.StatusNotFound
	case SyncInProgress:
		status = http.StatusConflict
	case StoragePathUnavailable, NotPersisted:
		status = http.StatusInternalServerError
	case gittransport.DNSResolutionFailed:
		status = http.StatusServiceUnavailable
	}
	return &Error{Status: status, Code: code}
}

// Service runs one repository synchronization.
type Service struct {
	Root    context.Context
	DataDir string
	Pool    *pgxpool.Pool
	Lookup  gittransport.Lookup
	Client  *gittransport.Client
}

type job struct {
	opID, repoID, correlation, url, branch string
	hadPin                                 bool
}

// Start commits the syncing transaction and continues the fetch on the
// connection that holds the advisory lock. It returns when the 202 body is known.
func (s *Service) Start(ctx context.Context, repositoryID, correlationID string) (string, string, error) {
	if s == nil || s.Pool == nil {
		return "", "", fail(NotPersisted)
	}
	if !validID(repositoryID) {
		return "", "", fail(NotFound)
	}
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return "", "", fail(NotPersisted)
	}
	locked, err := tryLock(ctx, conn, repositoryID)
	if err != nil {
		conn.Release()
		return "", "", fail(NotPersisted)
	}
	if !locked {
		opID, status, blocked, qErr := inflight(ctx, conn, repositoryID)
		conn.Release()
		if qErr != nil {
			return "", "", fail(NotPersisted)
		}
		if blocked {
			return "", "", fail(SyncInProgress)
		}
		if opID != "" {
			return opID, status, nil
		}
		return "", "", fail(SyncInProgress)
	}
	row, err := loadRepo(ctx, conn, repositoryID)
	if err != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		if errors.Is(err, errMissing) {
			return "", "", fail(NotFound)
		}
		return "", "", fail(NotPersisted)
	}
	if row.Status == "syncing" {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", fail(SyncInProgress)
	}
	if _, err := remoteurl.Check(row.URL); err != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", fail(gittransport.CodeOf(err))
	}
	if _, pathErr := mirrorPath(s.DataDir, repositoryID); pathErr != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", pathErr
	}
	opID, err := newUUID()
	if err != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", fail(NotPersisted)
	}
	eventID, err := newUUID()
	if err != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", fail(NotPersisted)
	}
	if err := startTx(ctx, conn, opID, eventID, repositoryID, correlationID); err != nil {
		unlock(ctx, conn, repositoryID)
		conn.Release()
		return "", "", fail(NotPersisted)
	}
	root := s.Root
	if root == nil {
		root = context.Background()
	}
	go s.worker(root, conn, job{
		opID: opID, repoID: repositoryID, correlation: correlationID,
		url: row.URL, branch: row.DefaultBranch, hadPin: row.Cached != nil,
	})
	return opID, "running", nil
}

func (s *Service) worker(root context.Context, conn *pgxpool.Conn, job job) {
	heldCheckout := false
	defer func() {
		if heldCheckout {
			_ = dblock.UnlockExclusive(context.Background(), conn, dblock.CheckoutClass, job.repoID)
		}
		unlock(context.Background(), conn, job.repoID)
		dblock.Release(conn)
	}()
	ctx, cancel := context.WithTimeout(root, gittransport.NetworkPhaseLimit)
	defer cancel()
	if err := dblock.LockExclusive(ctx, conn, dblock.CheckoutClass, job.repoID); err != nil {
		code := GitTimeout
		if ctx.Err() == nil {
			code = NotPersisted
		}
		_ = failureTx(context.Background(), conn, job, code)
		return
	}
	heldCheckout = true
	measured, code := s.fetch(ctx, job)
	if code == "" {
		if err := successTx(context.Background(), conn, job, measured); err != nil {
			_ = failureTx(context.Background(), conn, job, NotPersisted)
		}
		return
	}
	if ctx.Err() != nil && code == gittransport.UpstreamUnavailable {
		code = GitTimeout
	}
	_ = failureTx(context.Background(), conn, job, code)
}

func (s *Service) fetch(ctx context.Context, job job) (measured, string) {
	client := s.Client
	if client == nil {
		client = &gittransport.Client{Lookup: s.Lookup}
	}
	session, err := client.Discover(ctx, job.url)
	if err != nil {
		return measured{}, transportCode(err)
	}
	adv := session.Advertisement()
	refName := "refs/heads/" + job.branch
	var want string
	for _, ref := range adv.Refs {
		if ref.Name == refName {
			want = ref.ID
			break
		}
	}
	if want == "" {
		return measured{}, UpstreamUnavailable
	}
	path, pathErr := mirrorPath(s.DataDir, job.repoID)
	if pathErr != nil {
		return measured{}, pathErr.Code
	}
	existed := false
	if st, statErr := os.Stat(path); statErr == nil && st.IsDir() {
		existed = true
	}
	if !existed {
		if err := initMirror(ctx, path, adv.Format); err != nil {
			return measured{}, gitCode(err)
		}
	} else if format, err := objectFormat(ctx, path); err != nil || format != adv.Format {
		return measured{}, UpstreamUnavailable
	}
	var haves []string
	if existed {
		haves, err = haveLines(ctx, path, adv.Format)
		if err != nil {
			return measured{}, gitCode(err)
		}
	}
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- session.Upload(ctx, haves, pw)
		_ = pw.Close()
	}()
	packErr := indexPack(ctx, path, job.opID, pr)
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	upErr := <-errCh
	_ = pr.Close()
	if upErr != nil || packErr != nil {
		if packErr != nil {
			log.Printf("sync index-pack failed: %s", packErr.Error())
		}
		removeKeep(path, job.opID)
		removeTmpPacks(path)
		if upErr != nil {
			return measured{}, transportCode(upErr)
		}
		return measured{}, gitCode(packErr)
	}
	for _, ref := range adv.Refs {
		if ref.Peel == "" {
			continue
		}
		got, err := peelTo(ctx, path, ref.ID)
		if err != nil || got != ref.Peel {
			removeKeep(path, job.opID)
			return measured{}, UpstreamUnavailable
		}
	}
	kind, err := objectType(ctx, path, want)
	if err != nil || kind != "commit" {
		removeKeep(path, job.opID)
		return measured{}, UpstreamUnavailable
	}
	saved, err := applyRefs(ctx, path, adv)
	if err != nil {
		removeKeep(path, job.opID)
		return measured{}, gitCode(err)
	}
	got, err := revParse(ctx, path, refName)
	kind, kindErr := objectType(ctx, path, got)
	if err != nil || got != want || kindErr != nil || kind != "commit" {
		_ = compensate(ctx, path, saved)
		removeKeep(path, job.opID)
		return measured{}, UpstreamUnavailable
	}
	removeKeep(path, job.opID)
	out := measured{format: adv.Format, pin: want, countSrc: "unavailable", diskSrc: "unavailable"}
	if n, ok := countObjects(context.Background(), path); ok {
		out.count = &n
		out.countSrc = "git_cat_file"
	}
	if n, ok := diskBytes(path); ok {
		out.disk = &n
		out.diskSrc = "directory_walk"
	}
	return out, ""
}

func gitCode(err error) string {
	if errors.Is(err, errTimeout) {
		return GitTimeout
	}
	return UpstreamUnavailable
}

func transportCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return GitTimeout
	}
	return gittransport.CodeOf(err)
}

func validID(id string) bool {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func newUUID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	raw := hex.EncodeToString(buf[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32], nil
}
