//go:build linux

package benchmark

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type linuxProcesses struct{}
type linuxProcessHandle int

func (linuxProcesses) open(pid int) (processHandle, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, err
	}
	return linuxProcessHandle(fd), nil
}

func (h linuxProcessHandle) signal(sig unix.Signal) error {
	return unix.PidfdSendSignal(int(h), sig, nil, 0)
}

func (h linuxProcessHandle) close() { _ = unix.Close(int(h)) }

func readProcessStat(pid int) (processIdentity, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return processIdentity{}, err
	}
	return parseProcessStat(string(raw), pid)
}

func parseProcessStat(raw string, pid int) (processIdentity, error) {
	// comm may contain spaces, parentheses, and newlines. Fields after its
	// final ')' begin with state (field 3); starttime is field 22.
	end := strings.LastIndex(raw, ")")
	begin := strings.Index(raw, " (")
	if begin < 0 || end < begin || raw[:begin] != strconv.Itoa(pid) {
		return processIdentity{}, errProcessReconciliation
	}
	fields := strings.Fields(raw[end+1:])
	if len(fields) < 20 || len(fields[0]) != 1 {
		return processIdentity{}, errProcessReconciliation
	}
	pgid, pgErr := strconv.Atoi(fields[2])
	start, startErr := strconv.ParseUint(fields[19], 10, 64)
	// Kernel/boot processes may have zero ticks or PGID 0. They must remain
	// readable during a /proc scan; managed identities are checked separately.
	if pgErr != nil || startErr != nil || pgid < 0 {
		return processIdentity{}, errProcessReconciliation
	}
	return processIdentity{PID: pid, PGID: pgid, Start: start, State: fields[0][0]}, nil
}

func (linuxProcesses) inspect(pid int) (processIdentity, error) {
	before, err := readProcessStat(pid)
	if err != nil || before.exited() {
		return before, err
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return processIdentity{}, err
	}
	after, err := readProcessStat(pid)
	if err != nil {
		return processIdentity{}, err
	}
	if before.PID != after.PID || before.Start != after.Start || before.PGID != after.PGID {
		return processIdentity{}, errProcessReconciliation
	}
	if after.exited() {
		return after, nil
	}
	prefix := []byte(processCookieEnv + "=")
	found := false
	for _, value := range bytes.Split(raw, []byte{0}) {
		if bytes.HasPrefix(value, prefix) {
			if found {
				return processIdentity{}, errProcessReconciliation
			}
			found = true
			after.Cookie = string(value[len(prefix):])
		}
	}
	return after, nil
}

func (p linuxProcesses) group(pgid int) ([]processIdentity, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var members []processIdentity
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := readProcessStat(pid)
		if processGone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if stat.PGID == pgid {
			member, err := p.inspect(pid)
			if processGone(err) {
				continue
			}
			if err != nil || member.PGID != pgid || member.Start != stat.Start {
				return nil, errProcessReconciliation
			}
			members = append(members, member)
		}
	}
	return members, nil
}
