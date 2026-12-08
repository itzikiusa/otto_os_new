package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"strings"
	"syscall"
	"testing"
)

type policyReader struct {
	rows              []processidentity.Basic
	argv              map[processidentity.PID][]string
	argReads, signals []processidentity.PID
	missing           bool
}

func (r *policyReader) ListBasic(context.Context) ([]processidentity.Basic, error) {
	return r.rows, nil
}
func (r *policyReader) InspectBasic(_ context.Context, pid processidentity.PID) (*processidentity.Basic, error) {
	if r.missing {
		return nil, nil
	}
	for _, b := range r.rows {
		if b.PID == pid {
			copy := b
			return &copy, nil
		}
	}
	return nil, nil
}
func (r *policyReader) Arguments(_ context.Context, pid processidentity.PID, _ processidentity.Birth) ([]string, error) {
	r.argReads = append(r.argReads, pid)
	return r.argv[pid], nil
}
func (r *policyReader) Signal(_ context.Context, pid processidentity.PID, _ processidentity.Birth, _ syscall.Signal) (bool, error) {
	r.signals = append(r.signals, pid)
	r.missing = true
	return true, nil
}
func TestRecoveryReadsNoUnrelatedArgumentsAndValidatesAllBeforeSignals(t *testing.T) {
	ids, _ := identityFixture(t)
	uid := uint32(42)
	otherUID := uint32(7)
	r := &policyReader{argv: map[processidentity.PID][]string{}}
	unrelated := "/unrelated/agent"
	for _, b := range []processidentity.Basic{{PID: 1, PPID: 1, RealUID: &uid, Executable: &unrelated}, {PID: 2, PPID: 1, RealUID: &otherUID, Executable: &ids[0].executable}, {PID: 3, PPID: 1, RealUID: &uid, Executable: &ids[0].executable}, {PID: 4, PPID: 999, RealUID: &uid, Executable: &ids[1].executable}} {
		r.rows = append(r.rows, b)
		r.argv[b.PID] = []string{"bin", "--config", ids[0].config}
	}
	if err := recoverCandidates(context.Background(), r, ids); err == nil || !strings.Contains(err.Error(), "live owner") {
		t.Fatal(err)
	}
	if len(r.signals) != 0 {
		t.Fatal("signalled orphan before checking live owner", r.signals)
	}
	for _, pid := range r.argReads {
		if pid == 1 || pid == 2 {
			t.Fatal("unrelated argv inspected", r.argReads)
		}
	}
}
func TestRecoveryUnknownUIDRefusesBeforeArgumentsAndRejectsNineOrphans(t *testing.T) {
	ids, _ := identityFixture(t)
	r := &policyReader{rows: []processidentity.Basic{{PID: 7, PPID: 1, Executable: &ids[0].executable}}, argv: map[processidentity.PID][]string{}}
	if _, err := snapshotManaged(context.Background(), r, ids); err == nil {
		t.Fatal("unknown uid allowed")
	}
	if len(r.argReads) != 0 {
		t.Fatal(r.argReads)
	}
	uid := uint32(42)
	r.rows = nil
	for pid := 1; pid <= 9; pid++ {
		id := processidentity.PID(pid)
		r.rows = append(r.rows, processidentity.Basic{PID: id, PPID: 1, RealUID: &uid, Executable: &ids[0].executable})
		r.argv[id] = []string{"bin", "--config", ids[0].config}
	}
	if err := recoverCandidates(context.Background(), r, ids); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatal(err)
	}
	if len(r.signals) != 0 {
		t.Fatal(r.signals)
	}
}
func TestRecoveryStaleBirthNeverSignalsAndParentChangeRefuses(t *testing.T) {
	ids, _ := identityFixture(t)
	uid := uint32(42)
	r := &policyReader{rows: []processidentity.Basic{{PID: 7, PPID: 1, RealUID: &uid, Executable: &ids[0].executable, Birth: processidentity.Birth{Seconds: 100, Fraction: 2}}}, argv: map[processidentity.PID][]string{7: {"bin", "--config", ids[0].config}}}
	stale := candidate{pid: 7, birth: processidentity.Birth{Seconds: 100, Fraction: 1}, identity: ids[0]}
	if alive, err := revalidateAndSignal(context.Background(), r, stale, &termSignal); alive || err != nil || len(r.signals) != 0 {
		t.Fatal(alive, err, r.signals)
	}
	stale.birth = processidentity.Birth{Seconds: 100, Fraction: 2}
	r.rows[0].PPID = 2
	if alive, err := revalidateAndSignal(context.Background(), r, stale, &termSignal); alive || err == nil || len(r.signals) != 0 {
		t.Fatal(alive, err, r.signals)
	}
	if _, err := snapshotManaged(context.Background(), r, nil); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
