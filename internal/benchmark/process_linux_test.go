//go:build linux

package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const testProcessRun = "11111111-1111-4111-8111-111111111111"
const testProcessCookie = "0123456789abcdef0123456789abcdef"

func processTestRoot(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	if err := os.MkdirAll(runtimeDir(data, testProcessRun), 0o700); err != nil {
		t.Fatal(err)
	}
	return data
}

func testProcessRecord() procRecord {
	return procRecord{RunID: testProcessRun, PID: 41000, PGID: 41000, Start: 100,
		Cookie: testProcessCookie, Born: time.Now().UTC(), State: "active"}
}

func fakeIdentity(rec procRecord) processIdentity {
	return processIdentity{PID: rec.PID, PGID: rec.PGID, Start: rec.Start, Cookie: rec.Cookie, State: 'S'}
}

type fakeProcessSignal struct {
	pid   int
	start uint64
	sig   unix.Signal
}

// Fake numeric IDs never reach the OS. Each handle binds one fake generation.
type fakeProcesses struct {
	members                       map[int]processIdentity
	signals                       []fakeProcessSignal
	inspectErr, groupErr, openErr error
	onOpen                        func(int)
	onSignal                      func(int, unix.Signal)
	ignoreTerm, ignoreKill        bool
	closes                        int
}

func (f *fakeProcesses) inspect(pid int) (processIdentity, error) {
	if f.inspectErr != nil {
		return processIdentity{}, f.inspectErr
	}
	p, ok := f.members[pid]
	if !ok {
		return processIdentity{}, unix.ESRCH
	}
	return p, nil
}

func (f *fakeProcesses) group(pgid int) ([]processIdentity, error) {
	if f.groupErr != nil {
		return nil, f.groupErr
	}
	var out []processIdentity
	for _, p := range f.members {
		if p.PGID == pgid {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeProcesses) open(pid int) (processHandle, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	p, ok := f.members[pid]
	if !ok {
		return nil, unix.ESRCH
	}
	h := &fakeProcessHandle{owner: f, pid: pid, start: p.Start}
	if f.onOpen != nil {
		f.onOpen(pid)
	}
	return h, nil
}

type fakeProcessHandle struct {
	owner *fakeProcesses
	pid   int
	start uint64
}

func (h *fakeProcessHandle) close() { h.owner.closes++ }
func (h *fakeProcessHandle) signal(sig unix.Signal) error {
	f := h.owner
	if f.onSignal != nil {
		f.onSignal(h.pid, sig)
	}
	p, exists := f.members[h.pid]
	if !exists || p.Start != h.start {
		return unix.ESRCH
	}
	if sig != 0 {
		f.signals = append(f.signals, fakeProcessSignal{h.pid, h.start, sig})
		if (sig == unix.SIGTERM && !f.ignoreTerm) || (sig == unix.SIGKILL && !f.ignoreKill) {
			delete(f.members, h.pid)
		}
	}
	return nil
}

func fakeSupervisor(rec procRecord) (processSupervisor, *fakeProcesses) {
	f := &fakeProcesses{members: map[int]processIdentity{rec.PID: fakeIdentity(rec)}}
	s := linuxSupervisor()
	s.processes = f
	s.budget = 400 * time.Millisecond
	return s, f
}

func putProcessRecord(t *testing.T, data string, rec procRecord) {
	t.Helper()
	dir, err := openProcessDirectory(data, testProcessRun)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.close()
	if err := persistProcessRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
}

func TestProcessRecoveryRejectsUnverifiedIdentity(t *testing.T) {
	for _, kind := range []string{"stale_pid", "wrong_cookie", "wrong_group", "missing_start", "missing_cookie", "wrong_run", "wrong_state", "unreadable_environment", "unreadable_group", "pidfd_unavailable", "foreign_descendant"} {
		t.Run(kind, func(t *testing.T) {
			rec := testProcessRecord()
			s, f := fakeSupervisor(rec)
			p := f.members[rec.PID]
			switch kind {
			case "stale_pid":
				p.Start++
			case "wrong_cookie":
				p.Cookie = strings.Repeat("f", 32)
			case "wrong_group":
				p.PGID++
			case "missing_start":
				rec.Start = 0
			case "missing_cookie":
				rec.Cookie = ""
			case "wrong_run":
				rec.RunID = "different-run"
			case "wrong_state":
				rec.State = "unknown"
			case "unreadable_environment":
				f.inspectErr = unix.EACCES
			case "unreadable_group":
				f.groupErr = unix.EACCES
			case "pidfd_unavailable":
				f.openErr = unix.ENOSYS
			case "foreign_descendant":
				f.members[41001] = processIdentity{PID: 41001, PGID: rec.PGID, Start: 101, Cookie: "foreign", State: 'S'}
			}
			f.members[rec.PID] = p
			data := processTestRoot(t)
			putProcessRecord(t, data, rec)
			err := s.recover(context.Background(), data)
			if !errors.Is(err, errProcessReconciliation) {
				t.Fatal("unverified record was accepted")
			}
			if len(f.signals) != 0 {
				t.Fatal("unverified process was signalled")
			}
			if _, ok := f.members[rec.PID]; !ok {
				t.Fatal("unrelated process did not survive")
			}
			if _, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json")); err != nil {
				t.Fatal("ambiguous record removed")
			}
			if strings.Contains(err.Error(), rec.Cookie) && rec.Cookie != "" {
				t.Fatal("cookie disclosed")
			}
		})
	}
}

func TestProcessRecoveryPIDReuseDuringOpen(t *testing.T) {
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	f.onOpen = func(pid int) {
		p := f.members[pid]
		p.Start++
		p.Cookie = "unrelated"
		f.members[pid] = p
		f.onOpen = nil
	}
	// Revalidation/pidfd liveness must never deliver a signal to the new PID.
	_ = s.terminate(context.Background(), rec)
	if len(f.signals) != 0 || f.members[rec.PID].Cookie != "unrelated" {
		t.Fatal("reused PID was signalled")
	}
	if f.closes == 0 {
		t.Fatal("pidfd leaked")
	}
}

func TestProcessRecoveryPIDReuseAfterValidation(t *testing.T) {
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	f.onSignal = func(pid int, sig unix.Signal) {
		if sig != 0 {
			p := f.members[pid]
			p.Start++
			p.Cookie = "unrelated"
			f.members[pid] = p
			f.onSignal = nil
		}
	}
	if err := s.terminate(context.Background(), rec); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("reuse must remain ambiguous")
	}
	if len(f.signals) != 0 || f.members[rec.PID].Cookie != "unrelated" {
		t.Fatal("reused PID was signalled")
	}
}

func TestProcessRecoveryMissingProcessAndArtifacts(t *testing.T) {
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	delete(f.members, rec.PID)
	data := processTestRoot(t)
	putProcessRecord(t, data, rec)
	art := artifactDir(data, testProcessRun)
	if err := os.MkdirAll(art, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"config.json", "workers.jsonl", "metrics.json", "summary.json", "README.md"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(art, name), []byte("preserved "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := s.recover(context.Background(), data); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.signals) != 0 {
		t.Fatal("missing process caused a signal")
	}
	if _, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json")); !os.IsNotExist(err) {
		t.Fatal("record not retired")
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(art, name))
		if err != nil || string(b) != "preserved "+name {
			t.Fatal("artifact changed")
		}
	}
}

func TestProcessRecoverySurvivingDescendants(t *testing.T) {
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	delete(f.members, rec.PID)
	f.members[41001] = processIdentity{PID: 41001, PGID: rec.PGID, Start: 101, Cookie: rec.Cookie, State: 'S'}
	if err := s.terminate(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if len(f.signals) != 1 || f.signals[0].pid != 41001 || f.signals[0].sig != unix.SIGTERM {
		t.Fatal("descendant not terminated")
	}
}

func TestProcessRecoveryEscalationAndExitConfirmation(t *testing.T) {
	for _, survives := range []bool{false, true} {
		t.Run(strconv.FormatBool(survives), func(t *testing.T) {
			rec := testProcessRecord()
			s, f := fakeSupervisor(rec)
			f.ignoreTerm = true
			f.ignoreKill = survives
			data := processTestRoot(t)
			putProcessRecord(t, data, rec)
			err := s.recover(context.Background(), data)
			if (err != nil) != survives {
				t.Fatal("incorrect exit result")
			}
			if len(f.signals) != 2 || f.signals[0].sig != unix.SIGTERM || f.signals[1].sig != unix.SIGKILL {
				t.Fatal("incorrect escalation")
			}
			_, statErr := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json"))
			if survives && statErr != nil {
				t.Fatal("live record removed")
			}
		})
	}
}

func helperProcess(ctx context.Context, mode, data string) *exec.Cmd {
	cmd := execCommand(ctx, os.Args[0], "-test.run=^TestProcessHelper$")
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "SELENE_PROCESS_TEST_") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "SELENE_PROCESS_TEST_MODE="+mode, "SELENE_PROCESS_TEST_DATA="+data)
	return cmd
}

// This helper executes only when explicitly launched by the tests below. Every
// process is test-owned, has a bounded lifetime, and writes only under TempDir.
func TestProcessHelper(t *testing.T) {
	mode := os.Getenv("SELENE_PROCESS_TEST_MODE")
	if mode == "" {
		return
	}
	data := os.Getenv("SELENE_PROCESS_TEST_DATA")
	if mode == "launcher" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := releaseChild(data, testProcessRun, helperProcess(ctx, "leader", data)); err != nil {
			os.Exit(5)
		}
		os.Exit(0)
	}
	if mode == "sleeper" {
		time.Sleep(15 * time.Second)
		os.Exit(0)
	}
	fd, _ := strconv.Atoi(os.Getenv("SELENE_BENCH_FD"))
	gate := os.NewFile(uintptr(fd), "gate")
	readyFD, _ := strconv.Atoi(os.Getenv("SELENE_BENCH_READY_FD"))
	ready := os.NewFile(uintptr(readyFD), "ready")
	if _, err := ready.Write([]byte{1}); err != nil {
		os.Exit(11)
	}
	ready.Close()
	var b [1]byte
	n, err := gate.Read(b[:])
	gate.Close()
	if err != nil || n != 1 || b[0] != 1 {
		os.Exit(6)
	}
	if err := os.WriteFile(filepath.Join(data, "work"), []byte("started"), 0o600); err != nil {
		os.Exit(7)
	}
	if mode == "leader" {
		child := helperProcess(context.Background(), "sleeper", data)
		child.SysProcAttr = nil // Descendant stays in the managed leader's group.
		if err := child.Start(); err != nil {
			os.Exit(8)
		}
		if err := os.WriteFile(filepath.Join(data, "descendant"), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			os.Exit(9)
		}
		time.Sleep(15 * time.Second)
		_ = child.Wait()
	}
	if mode == "fail" {
		os.Exit(10)
	}
	os.Exit(0)
}

func TestProcessIdentityPersistenceAndCompletion(t *testing.T) {
	for _, mode := range []string{"complete", "fail"} {
		t.Run(mode, func(t *testing.T) {
			data := processTestRoot(t)
			s := linuxSupervisor()
			checked := false
			s.persist = func(dir *processDirectory, rec procRecord) error {
				if rec.State == "active" {
					if !rec.valid(testProcessRun) {
						t.Fatal("incomplete identity")
					}
					actual, err := (linuxProcesses{}).inspect(rec.PID)
					if err != nil || actual.Start != rec.Start || actual.PGID != rec.PGID || actual.Cookie != rec.Cookie {
						t.Fatal("actual identity or inherited cookie differs")
					}
					if _, err := os.Stat(filepath.Join(data, "work")); !os.IsNotExist(err) {
						t.Fatal("work began before persistence")
					}
					checked = true
				}
				if err := persistProcessRecord(dir, rec); err != nil {
					return err
				}
				stored, err := dir.read()
				if err != nil || stored != rec {
					t.Fatal("durable identity differs")
				}
				info, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json"))
				if err != nil || info.Mode().Perm() != 0o600 {
					t.Fatal("cookie record permissions")
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := s.launch(data, testProcessRun, helperProcess(ctx, mode, data))
			if (err != nil) != (mode == "fail") || !checked {
				t.Fatalf("launch outcome: %v", err)
			}
			if _, err := os.Stat(filepath.Join(data, "work")); err != nil {
				t.Fatal("work was not released")
			}
			if _, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json")); !os.IsNotExist(err) {
				t.Fatal("completed record remains")
			}
			if err := s.recover(context.Background(), data); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type failedInspection struct{ linuxProcesses }

func (failedInspection) inspect(int) (processIdentity, error) { return processIdentity{}, unix.EACCES }

func TestProcessFailureBeforeReleasePreventsWork(t *testing.T) {
	for _, phase := range []string{"inspection", "persistence", "after_fsync"} {
		t.Run(phase, func(t *testing.T) {
			data := processTestRoot(t)
			s := linuxSupervisor()
			persisted := false
			if phase == "inspection" {
				s.processes = failedInspection{}
			} else {
				s.persist = func(dir *processDirectory, rec procRecord) error {
					persisted = true
					if phase == "after_fsync" {
						if err := persistProcessRecord(dir, rec); err != nil {
							return err
						}
					}
					return unix.EIO
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := helperProcess(ctx, "complete", data)
			if err := s.launch(data, testProcessRun, cmd); !errors.Is(err, errProcessReconciliation) {
				t.Fatal("gate failure not reported")
			}
			if phase != "inspection" && !persisted {
				t.Fatal("persistence failure was not exercised")
			}
			if cmd.ProcessState == nil || !cmd.ProcessState.Exited() && cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatal("blocked child not reaped")
			}
			if _, err := os.Stat(filepath.Join(data, "work")); !os.IsNotExist(err) {
				t.Fatal("work escaped failed gate")
			}
			if err := reapRecorded(context.Background(), data); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestProcessHarnessRejectsGateEOFAndInvalidByte(t *testing.T) {
	for _, input := range []string{"", "x"} {
		t.Run(strconv.Itoa(len(input)), func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := execCommand(ctx, "python3", filepath.Join("..", "..", "tools", "benchmark_harness", "harness.py"))
			cmd.ExtraFiles = []*os.File{r}
			cmd.Env = append(os.Environ(), "SELENE_BENCH_FD=3")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				r.Close()
				w.Close()
				t.Fatal(err)
			}
			r.Close()
			_, _ = w.Write([]byte(input))
			w.Close()
			if err := cmd.Wait(); err == nil || stderr.Len() != 0 {
				t.Fatal("harness proceeded past rejected gate")
			}
		})
	}
}

func TestProcessRecoveryRealOrphanGroup(t *testing.T) {
	data := processTestRoot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	launcher := helperProcess(ctx, "launcher", data)
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = launcher.Process.Kill(); _ = launcher.Wait() })
	var rec procRecord
	var descendant int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, e1 := os.ReadFile(filepath.Join(runtimeDir(data, testProcessRun), "process.json"))
		child, e2 := os.ReadFile(filepath.Join(data, "descendant"))
		if e1 == nil && e2 == nil && json.Unmarshal(raw, &rec) == nil {
			descendant, _ = strconv.Atoi(string(child))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !rec.valid(testProcessRun) || descendant <= 1 {
		t.Fatal("managed group did not start")
	}
	// Pin only our test-created processes for emergency cleanup, even if the
	// implementation under test fails. No numeric process-group kill is used.
	for _, pid := range []int{rec.PID, descendant} {
		h, err := (linuxProcesses{}).open(pid)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := (linuxProcesses{}).inspect(pid)
		if err != nil || !matchesProcess(rec, actual) {
			h.close()
			t.Fatal("test child identity not proven")
		}
		t.Cleanup(func() { _ = h.signal(unix.SIGKILL); h.close() })
	}
	if err := launcher.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = launcher.Wait() // Only the launcher is our child; recovery cannot waitpid its group.
	for i := 0; i < 2; i++ {
		if err := reapRecorded(context.Background(), data); err != nil {
			t.Fatal(err)
		}
	}
	for _, pid := range []int{rec.PID, descendant} {
		p, err := (linuxProcesses{}).inspect(pid)
		if err == nil && !p.exited() {
			t.Fatal("orphan still running")
		}
		if err != nil && !processGone(err) {
			t.Fatal(err)
		}
	}
}

func TestProcessRecoveryLegacyAndSymlinkRecordsFailClosed(t *testing.T) {
	for _, kind := range []string{"legacy", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			data := processTestRoot(t)
			path := filepath.Join(runtimeDir(data, testProcessRun), "process.json")
			outside := filepath.Join(data, "keep")
			if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
				t.Fatal(err)
			}
			if kind == "legacy" {
				if err := os.WriteFile(path, []byte(`{"pid":41000,"pgid":41000,"start":"","cookie":"old"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			}
			s, f := fakeSupervisor(testProcessRecord())
			if err := s.recover(context.Background(), data); !errors.Is(err, errProcessReconciliation) {
				t.Fatal("unsafe record accepted")
			}
			if len(f.signals) != 0 {
				t.Fatal("unsafe record signalled")
			}
			b, err := os.ReadFile(outside)
			if err != nil || string(b) != "untouched" {
				t.Fatal("link target changed")
			}
		})
	}
}

func TestProcessStatParsesCommandDelimiters(t *testing.T) {
	fields := []string{"S", "1", "41000"}
	for len(fields) < 19 {
		fields = append(fields, "0")
	}
	fields = append(fields, "12345", "0")
	p, err := parseProcessStat("41000 (name ) with\nspaces) "+strings.Join(fields, " "), 41000)
	if err != nil || p.Start != 12345 || p.PGID != 41000 {
		t.Fatal("incorrect stat field parsing")
	}
}

func TestProcessRecoveryWrongCookieRealProcessSurvives(t *testing.T) {
	data := processTestRoot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	child := helperProcess(ctx, "sleeper", data)
	child.Env = append(child.Env, processCookieEnv+"="+strings.Repeat("f", 32))
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	// The direct child is ours and not waited yet, so its PID cannot be reused.
	actual, err := readProcessStat(child.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	rec := testProcessRecord()
	rec.PID, rec.PGID, rec.Start = actual.PID, actual.PGID, actual.Start
	putProcessRecord(t, data, rec)
	if err := reapRecorded(ctx, data); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("wrong cookie was accepted")
	}
	if err := child.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("unrelated test child did not survive")
	}
}

func TestProcessRetirementFailurePreservesRecord(t *testing.T) {
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	delete(f.members, rec.PID)
	data := processTestRoot(t)
	putProcessRecord(t, data, rec)
	s.persist = func(*processDirectory, procRecord) error { return unix.EIO }
	if err := s.recover(context.Background(), data); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("retirement failure ignored")
	}
	if _, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "process.json")); err != nil {
		t.Fatal("record lost after failed retirement")
	}
	s.persist = persistProcessRecord
	for i := 0; i < 2; i++ {
		if err := s.recover(context.Background(), data); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProcessRecoveryMissingDataRootFailsClosed(t *testing.T) {
	data := filepath.Join(t.TempDir(), "missing")
	if err := reapRecorded(context.Background(), data); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("missing configured data root accepted")
	}
}

func TestProcessLaunchRequiresReadinessAcknowledgement(t *testing.T) {
	data := processTestRoot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	// This test child never acknowledges the gate. Cancellation ends the wait.
	cmd := helperProcess(ctx, "sleeper", data)
	if err := releaseChild(data, testProcessRun, cmd); !errors.Is(err, errProcessReconciliation) {
		t.Fatal("missing acknowledgement accepted")
	}
	if cmd.ProcessState == nil {
		t.Fatal("unreleased child not reaped")
	}
	if _, err := os.Stat(filepath.Join(data, "work")); !os.IsNotExist(err) {
		t.Fatal("unreleased child executed work")
	}
}
