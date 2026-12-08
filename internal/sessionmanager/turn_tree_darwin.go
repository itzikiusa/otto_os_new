//go:build darwin && cgo

package sessionmanager

/*
#cgo LDFLAGS: -lproc
#include <errno.h>
#include <libproc.h>
#include <mach/mach_time.h>
#include <sys/proc.h>
#include <sys/proc_info.h>
#include <sys/resource.h>
#include <stdint.h>

typedef struct {
	uint32_t parent;
	uint64_t birth;
	uint64_t user;
	uint64_t system;
} otto_turn_member;

static int otto_turn_process(int pid, otto_turn_member *member) {
	struct proc_bsdinfo before = {0}, after = {0};
	struct rusage_info_v0 usage = {0};
	if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &before, sizeof(before)) != sizeof(before) ||
	    before.pbi_pid != (uint32_t)pid || before.pbi_status == SZOMB)
		return ESRCH;
	if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)&usage) != 0)
		return errno ? errno : EIO;
	if (!usage.ri_proc_start_abstime || usage.ri_proc_exit_abstime ||
	    proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &after, sizeof(after)) != sizeof(after) ||
	    after.pbi_pid != before.pbi_pid || after.pbi_ppid != before.pbi_ppid ||
	    after.pbi_start_tvsec != before.pbi_start_tvsec ||
	    after.pbi_start_tvusec != before.pbi_start_tvusec || after.pbi_status == SZOMB)
		return ESRCH;
	member->parent = after.pbi_ppid;
	member->birth = usage.ri_proc_start_abstime;
	member->user = usage.ri_user_time;
	member->system = usage.ri_system_time;
	return 0;
}

static int otto_turn_children(int pid, int *buffer, int capacity, int *count) {
	errno = 0;
	// The length argument is bytes. The return value is the PID count.
	int n = proc_listchildpids(pid, buffer, capacity * (int)sizeof(int));
	if (n < 0 || (n == 0 && errno))
		return errno ? errno : EIO;
	if (n >= capacity)
		return EOVERFLOW;
	*count = n;
	return 0;
}
*/
import "C"
import (
	"context"
	"errors"
	"maps"
	"math/bits"
	"syscall"
)

const maxOwnedTurnProcesses = 4096

type turnTreeIncarnation struct {
	parent uint32
	birth  uint64
}

// macOS's setuid ps cannot launch inside the daemon's inherited sandbox.
// Probe the owned handle's tree directly, without enumerating the host's
// process list or inspecting command lines, environment or executable paths.
func ownedAgentTurnTable(root uint32) (func(context.Context) ([]agentProcRow, error), bool) {
	var original map[uint32]turnTreeIncarnation
	var clock C.mach_timebase_info_data_t
	clockOK := C.mach_timebase_info(&clock) == 0 && clock.numer != 0 && clock.denom != 0
	return func(ctx context.Context) ([]agentProcRow, error) {
		if !clockOK {
			return nil, errors.New("native turn CPU clock unavailable")
		}
		rows, current, err := darwinOwnedTurnTree(ctx, root, uint64(clock.numer), uint64(clock.denom))
		if err != nil {
			return nil, err
		}
		if original != nil && !maps.Equal(original, current) {
			return nil, errors.New("owned turn process tree changed during measurement")
		}
		original = current
		return rows, nil
	}, true
}

func darwinOwnedTurnTree(ctx context.Context, root uint32, numer, denom uint64) ([]agentProcRow, map[uint32]turnTreeIncarnation, error) {
	type edge struct{ pid, parent uint32 }
	pending := []edge{{pid: root}}
	rows := make([]agentProcRow, 0, 8)
	seen := make(map[uint32]turnTreeIncarnation)
	var pids [maxOwnedTurnProcesses]C.int
	for len(pending) != 0 {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		target := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if _, exists := seen[target.pid]; exists || len(seen) >= maxOwnedTurnProcesses {
			return nil, nil, errors.New("ambiguous or oversized owned turn process tree")
		}
		var info C.otto_turn_member
		if code := C.otto_turn_process(C.int(target.pid), &info); code != 0 {
			return nil, nil, syscall.Errno(code)
		}
		parent := uint32(info.parent)
		if target.pid != root && parent != target.parent {
			return nil, nil, errors.New("owned turn descendant was reparented")
		}

		ticks, carry := bits.Add64(uint64(info.user), uint64(info.system), 0)
		hi, lo := bits.Mul64(ticks, numer)
		if carry != 0 || hi >= denom {
			return nil, nil, errors.New("owned turn CPU counter overflow")
		}
		nanoseconds, _ := bits.Div64(hi, lo, denom)
		rows = append(rows, agentProcRow{pid: target.pid, ppid: parent, cpu: nanoseconds / 1_000_000})
		seen[target.pid] = turnTreeIncarnation{parent, uint64(info.birth)}
		var count C.int
		if code := C.otto_turn_children(C.int(target.pid), &pids[0], C.int(len(pids)), &count); code != 0 {
			return nil, nil, syscall.Errno(code)
		}
		if len(seen)+len(pending)+int(count) > maxOwnedTurnProcesses {
			return nil, nil, errors.New("owned turn process tree exceeds limit")
		}
		for _, pid := range pids[:int(count)] {
			if pid <= 0 {
				return nil, nil, errors.New("invalid owned turn descendant PID")
			}
			pending = append(pending, edge{uint32(pid), target.pid})
		}
	}
	return rows, seen, ctx.Err()
}
