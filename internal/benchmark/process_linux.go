//go:build linux

package benchmark

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const processCookieEnv = "SELENE_BENCH_PROCESS_COOKIE"
const processRecoveryBudget = 2 * time.Second

type procRecord struct {
	RunID  string    `json:"run_id"`
	PID    int       `json:"pid"`
	PGID   int       `json:"pgid"`
	Start  uint64    `json:"start_ticks"`
	Cookie string    `json:"cookie"`
	Born   time.Time `json:"born"`
	State  string    `json:"state"`
}

func (r procRecord) valid(runID string) bool {
	return r.RunID == runID && processRunID(runID) && r.PID > 1 && r.PGID == r.PID &&
		r.Start > 0 && len(r.Cookie) == 32 && strings.Trim(r.Cookie, "0123456789abcdef") == "" &&
		!r.Born.IsZero() && (r.State == "active" || r.State == "retired")
}

type processIdentity struct {
	PID, PGID int
	Start     uint64
	Cookie    string
	State     byte
}

func (p processIdentity) exited() bool { return p.State == 'Z' || p.State == 'X' }

// A pidfd binds signals to an incarnation, not to a reusable numeric PID.
type processHandle interface {
	signal(unix.Signal) error
	close()
}

type processInspector interface {
	inspect(int) (processIdentity, error)
	group(int) ([]processIdentity, error)
	open(int) (processHandle, error)
}

type processSupervisor struct {
	processes processInspector
	persist   func(*processDirectory, procRecord) error
	budget    time.Duration
}

func linuxSupervisor() processSupervisor {
	return processSupervisor{processes: linuxProcesses{}, persist: persistProcessRecord, budget: processRecoveryBudget}
}

func execCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func releaseChild(data, runID string, cmd *exec.Cmd) error {
	return linuxSupervisor().launch(data, runID, cmd)
}

func (s processSupervisor) launch(data, runID string, cmd *exec.Cmd) error {
	dir, err := openProcessDirectory(data, runID)
	if err != nil {
		return errProcessReconciliation
	}
	defer dir.close()
	if _, err := dir.read(); !errors.Is(err, os.ErrNotExist) {
		// Never overwrite an identity that might still own running children.
		return errProcessReconciliation
	}
	cookie, err := newToken()
	if err != nil {
		return errGit
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return errGit
	}
	defer writeEnd.Close()
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		readEnd.Close()
		return errGit
	}
	defer readyRead.Close()
	cmd.ExtraFiles = []*os.File{readEnd, readyWrite}
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = nil
	for _, value := range env {
		if !strings.HasPrefix(value, processCookieEnv+"=") && !strings.HasPrefix(value, "SELENE_BENCH_FD=") && !strings.HasPrefix(value, "SELENE_BENCH_READY_FD=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, processCookieEnv+"="+cookie, "SELENE_BENCH_FD=3", "SELENE_BENCH_READY_FD=4")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = processRecoveryBudget
	if err := cmd.Start(); err != nil {
		readEnd.Close()
		readyWrite.Close()
		return errGit
	}
	readEnd.Close()
	readyWrite.Close()
	// Until Wait, this owned child cannot have its PID recycled. On any gate
	// failure kill and reap only that direct child; EOF must never release work.
	abort := func() {
		_ = cmd.Process.Kill()
		_ = writeEnd.Close()
		_ = cmd.Wait()
	}
	// Wait until the child is initialized and waiting at the release gate.
	// This also bounds failure when an executable does not implement the gate.
	var ready [1]byte
	if err := readyRead.SetReadDeadline(time.Now().Add(processRecoveryBudget)); err != nil {
		abort()
		return errProcessReconciliation
	}
	n, err := readyRead.Read(ready[:])
	if err != nil || n != 1 || ready[0] != 1 {
		abort()
		return fmt.Errorf("%w: child did not reach release gate", errProcessReconciliation)
	}
	actual, err := s.processes.inspect(cmd.Process.Pid)
	if err != nil {
		abort()
		return fmt.Errorf("%w: identity inspection failed", errProcessReconciliation)
	}
	if actual.PID != cmd.Process.Pid || actual.PGID != actual.PID || actual.Start == 0 || actual.exited() {
		abort()
		return fmt.Errorf("%w: child identity mismatch", errProcessReconciliation)
	}
	if !tokenEqual(actual.Cookie, cookie) {
		abort()
		return fmt.Errorf("%w: child capability mismatch", errProcessReconciliation)
	}
	rec := procRecord{RunID: runID, PID: actual.PID, PGID: actual.PGID, Start: actual.Start,
		Cookie: cookie, Born: time.Now().UTC(), State: "active"}
	if err := s.persist(dir, rec); err != nil {
		abort()
		// A rename may have completed before fsync failed. Preserve that record
		// for recovery rather than claiming durable retirement.
		return errProcessReconciliation
	}
	if _, err := writeEnd.Write([]byte{1}); err != nil {
		abort()
		if err := s.reconcile(context.Background(), dir, rec); err != nil {
			return err
		}
		return errGit
	}
	_ = writeEnd.Close()
	waitErr := cmd.Wait()
	// The leader may have exited while Git descendants remain. Do not retire
	// the record (or finish the run) until the entire verified group has exited.
	if err := s.reconcile(context.Background(), dir, rec); err != nil {
		return err
	}
	if waitErr != nil {
		return errGit
	}
	return nil
}

func reapRecorded(ctx context.Context, data string) error {
	return linuxSupervisor().recover(ctx, data)
}

func (s processSupervisor) recover(ctx context.Context, data string) error {
	root, err := openProcessRoot(data)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errProcessReconciliation
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return errProcessReconciliation
	}
	for _, entry := range entries {
		if ctx.Err() != nil || !entry.IsDir() || !processRunID(entry.Name()) {
			return errProcessReconciliation
		}
		dir, err := processDirectoryAt(int(root.Fd()), entry.Name())
		if err != nil {
			return errProcessReconciliation
		}
		rec, readErr := dir.read()
		if errors.Is(readErr, os.ErrNotExist) {
			dir.close()
			continue
		}
		if readErr != nil || !rec.valid(entry.Name()) {
			dir.close()
			return fmt.Errorf("%w: run %s", errProcessReconciliation, entry.Name())
		}
		err = s.reconcile(ctx, dir, rec)
		dir.close()
		if err != nil {
			return fmt.Errorf("%w: run %s", errProcessReconciliation, rec.RunID)
		}
	}
	return nil
}

func (s processSupervisor) reconcile(ctx context.Context, dir *processDirectory, rec procRecord) error {
	if err := s.terminate(ctx, rec); err != nil {
		return errProcessReconciliation
	}
	// Clone cleanup is safe only after verified descendants have stopped.
	// Never touch staged evidence or any of the D32 artifacts here.
	if err := removeCloneDirectory(dir.fd); err != nil {
		return errProcessReconciliation
	}
	rec.State = "retired"
	if err := s.persist(dir, rec); err != nil {
		return errProcessReconciliation
	}
	if err := dir.retire(); err != nil {
		return errProcessReconciliation
	}
	return nil
}

type pinnedProcess struct {
	identity processIdentity
	handle   processHandle
}

func closeProcesses(ps []pinnedProcess) {
	for _, p := range ps {
		p.handle.close()
	}
}

// Pin and validate every live member before sending any signal. The leader
// may be gone; surviving group members must carry its unguessable cookie and
// cannot predate it. Missing/unreadable credentials are ambiguous, not consent.
func (s processSupervisor) verifiedGroup(rec procRecord) ([]pinnedProcess, error) {
	leader, err := s.processes.inspect(rec.PID)
	if err == nil {
		if leader.PID != rec.PID || leader.PGID != rec.PGID || leader.Start != rec.Start ||
			(!leader.exited() && !tokenEqual(leader.Cookie, rec.Cookie)) {
			return nil, errProcessReconciliation
		}
	} else if !processGone(err) {
		return nil, errProcessReconciliation
	}
	members, err := s.processes.group(rec.PGID)
	if err != nil {
		return nil, errProcessReconciliation
	}
	var pinned []pinnedProcess
	fail := func() ([]pinnedProcess, error) {
		closeProcesses(pinned)
		return nil, errProcessReconciliation
	}
	for _, p := range members {
		if p.exited() {
			continue // Zombies cannot execute or be killed; their parent reaps them.
		}
		if !matchesProcess(rec, p) {
			return fail()
		}
		h, err := s.processes.open(p.PID)
		if processGone(err) {
			continue
		}
		if err != nil {
			return fail() // No unsafe numeric-kill fallback on old kernels.
		}
		current, inspectErr := s.processes.inspect(p.PID)
		aliveErr := h.signal(0)
		if inspectErr == nil && (current.Start != p.Start || current.PGID != p.PGID) {
			h.close()
			return fail()
		}
		if processGone(inspectErr) || processGone(aliveErr) {
			h.close()
			continue
		}
		if inspectErr == nil && current.exited() {
			h.close()
			continue
		}
		if inspectErr != nil || aliveErr != nil || current.Start != p.Start || !matchesProcess(rec, current) {
			h.close()
			return fail()
		}
		pinned = append(pinned, pinnedProcess{identity: current, handle: h})
	}
	return pinned, nil
}

func matchesProcess(rec procRecord, p processIdentity) bool {
	return p.PID > 1 && p.PGID == rec.PGID && p.Start >= rec.Start && !p.exited() &&
		(p.PID != rec.PID || p.Start == rec.Start) && tokenEqual(p.Cookie, rec.Cookie)
}

func (s processSupervisor) terminate(parent context.Context, rec procRecord) error {
	if !rec.valid(rec.RunID) {
		return errProcessReconciliation
	}
	ctx, cancel := context.WithTimeout(parent, s.budget)
	defer cancel()
	// Keep the existing two-second bound, reserving its final quarter for
	// SIGKILL and exit verification. Rescan to include descendants forked while
	// TERM was being handled. Never use kill(-pgid): it has a PID-reuse race.
	killAt := time.Now().Add(s.budget * 3 / 4)
	sent := map[processIdentity]unix.Signal{}
	empty := false
	for {
		if ctx.Err() != nil {
			return errProcessReconciliation
		}
		members, err := s.verifiedGroup(rec)
		if err != nil {
			return err
		}
		if len(members) == 0 {
			if empty {
				return nil
			}
			empty = true // Confirm with a fresh scan after a possible fork/exit race.
		} else {
			empty = false
		}
		sig := unix.SIGTERM
		if !time.Now().Before(killAt) {
			sig = unix.SIGKILL
		}
		for _, p := range members {
			if ctx.Err() != nil {
				closeProcesses(members)
				return errProcessReconciliation
			}
			if sent[p.identity] == sig {
				continue
			}
			err := p.handle.signal(sig)
			if err != nil && !processGone(err) {
				closeProcesses(members)
				return errProcessReconciliation
			}
			sent[p.identity] = sig
		}
		closeProcesses(members)
		select {
		case <-ctx.Done():
			return errProcessReconciliation
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func processGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH)
}
