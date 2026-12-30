//go:build linux

package benchmark

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHarnessTimeoutReapsDescendantsBeforeCloneCleanup(t *testing.T) {
	data := processTestRoot(t)
	harness, err := filepath.Abs(filepath.Join("..", "..", "tools", "benchmark_harness"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
import os,sys,subprocess
sys.path.insert(0, sys.argv[1])
import harness
os.write(int(os.environ['SELENE_BENCH_READY_FD']), b'\x01')
os.close(int(os.environ['SELENE_BENCH_READY_FD']))
if os.read(int(os.environ['SELENE_BENCH_FD']),1)!=b'\x01': sys.exit(1)
root=sys.argv[2]
clones=os.path.join(root,'benchmark-runtime',sys.argv[3],'clones')
os.mkdir(clones)
open(os.path.join(clones,'owned'),'w').write('temporary')
harness.GIT_TIMEOUT=0.3
child="import os,subprocess,sys,time; p=subprocess.Popen([sys.executable,'-c','import time; time.sleep(10)']); open(sys.argv[1],'w').write(str(p.pid)); time.sleep(10)"
try: harness.run([sys.executable,'-c',child,os.path.join(root,'descendant')])
except subprocess.TimeoutExpired: pass
`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := execCommand(ctx, "python3", "-c", script, harness, data, testProcessRun)
	if err := releaseChild(data, testProcessRun, cmd); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(data, "descendant"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := (linuxProcesses{}).inspect(pid)
	if err == nil && !p.exited() {
		t.Fatal("timeout descendant survived")
	}
	if _, err := os.Stat(filepath.Join(runtimeDir(data, testProcessRun), "clones")); !os.IsNotExist(err) {
		t.Fatal("clone directory remains")
	}
}

func TestCloneCleanupPreservesEvidenceAndOutsideLinks(t *testing.T) {
	data := processTestRoot(t)
	runtime := runtimeDir(data, testProcessRun)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runtime, "clones", "batch"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(runtime, "clones", "batch", "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"staged-batch", "staged-meta.json", "pending-result.json"} {
		if err := os.WriteFile(filepath.Join(runtime, name), []byte("evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rec := testProcessRecord()
	s, f := fakeSupervisor(rec)
	putProcessRecord(t, data, rec)
	f.ignoreTerm, f.ignoreKill = true, true
	if err := s.recover(context.Background(), data); err == nil {
		t.Fatal("live process allowed cleanup")
	}
	if _, err := os.Stat(filepath.Join(runtime, "clones")); err != nil {
		t.Fatal("clones removed before process exit")
	}
	delete(f.members, rec.PID)
	if err := s.recover(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{keep, filepath.Join(runtime, "staged-batch"), filepath.Join(runtime, "staged-meta.json"), filepath.Join(runtime, "pending-result.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("evidence or outside file removed")
		}
	}
}
