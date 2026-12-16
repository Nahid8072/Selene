//go:build linux

package benchmark

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type procRecord struct {
	PID    int       `json:"pid"`
	PGID   int       `json:"pgid"`
	Start  string    `json:"start"`
	Cookie string    `json:"cookie"`
	Born   time.Time `json:"born"`
}

func execCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func releaseChild(data, runID string, cmd *exec.Cmd) error {
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		return err
	}
	defer writeEnd.Close()
	cmd.ExtraFiles = []*os.File{readEnd}
	cmd.Env = append(cmd.Env, "SELENE_BENCH_FD=3")
	if err := cmd.Start(); err != nil {
		readEnd.Close()
		return err
	}
	readEnd.Close()
	cookie, err := newToken()
	if err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return err
	}
	rec := procRecord{PID: cmd.Process.Pid, PGID: cmd.Process.Pid, Cookie: cookie, Born: time.Now().UTC()}
	raw, _ := json.Marshal(rec)
	path := filepath.Join(runtimeDir(data, runID), "process.json")
	if err := atomicWrite(filepath.Dir(path), "process.json", raw); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return err
	}
	if _, err := writeEnd.Write([]byte{1}); err != nil {
		return err
	}
	return cmd.Wait()
}

func reapRecorded(data string) {
	roots := filepath.Join(data, "benchmark-runtime")
	entries, err := os.ReadDir(roots)
	if err != nil {
		return
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(roots, entry.Name(), "process.json"))
		if err != nil {
			continue
		}
		var rec procRecord
		if json.Unmarshal(raw, &rec) != nil || rec.PGID <= 0 {
			continue
		}
		_ = syscall.Kill(-rec.PGID, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if syscall.Kill(-rec.PGID, 0) != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = syscall.Kill(-rec.PGID, syscall.SIGKILL)
	}
}
