package adoption

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"otto/internal/desktop/ownedchild"
	"otto/internal/settings"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"testing"
)

// Reflection keeps these controls executable on the original domain, with an
// assertion identifying the missing boundary rather than a missing-API compile.
type startupAdmissionProof interface {
	ValidateStartup(context.Context, string, string) error
}

func committedAdmission(t *testing.T, p *Prepared) (startupAdmissionProof, error) {
	t.Helper()
	method := reflect.ValueOf(p).MethodByName("CommittedStartupAdmission")
	if !method.IsValid() {
		t.Fatal("committed handoff has no readonly headless startup admission")
	}
	result := method.Call([]reflect.Value{reflect.ValueOf(context.Background())})
	if len(result) != 2 {
		t.Fatal("committed startup admission has wrong result shape")
	}
	if !result[1].IsNil() {
		return nil, result[1].Interface().(error)
	}
	proof, ok := result[0].Interface().(startupAdmissionProof)
	if !ok {
		t.Fatal("committed admission cannot validate exact target profile/origin")
	}
	return proof, nil
}

func TestCommittedStartupAdmissionNeedsNoOldInstallationOrNativeView(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	target, err := state.Open(context.Background(), filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	const retained = `{"changedAfterCommitted":true}`
	if err := settings.New(target).Put(context.Background(), "startup-kept-setting", json.RawMessage(retained)); err != nil {
		_ = target.Close()
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	// The committed policy has NO permanent dependency on old captures/locks.
	// This does not claim first activation exclusivity from missing paths.
	for path := range f.sourceTrees {
		if err := os.Rename(path, path+"-unavailable"); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	proof, err := committedAdmission(t, loaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), f.input.TargetAPIOrigin); err != nil {
		t.Fatal("durable committed target was not admitted headlessly", err)
	}
	if status(t, loaded, f.input) != "committed" {
		t.Fatal("headless admission reset/reimported committed generation")
	}
	opened, err := state.Open(context.Background(), filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	value, err := settings.New(opened).Get(context.Background(), "startup-kept-setting")
	if err != nil || string(value) != retained {
		t.Fatal("committed admission rewrote legitimate target state", err)
	}
}

func TestUncommittedStartupCannotUseCommittedAdmission(t *testing.T) {
	for _, phase := range []string{"prepared", "data_ready", "normal_starting"} {
		t.Run(phase, func(t *testing.T) {
			f := fixture(t)
			p := prepare(t, f)
			if phase != "prepared" {
				begin(t, p, f.input)
				dataReady(t, p, f.input)
			}
			if phase == "normal_starting" {
				if _, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := committedAdmission(t, p); err == nil {
				t.Fatal("uncommitted activation acquired headless restart authority")
			}
			after, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
			if err != nil || string(after) != string(before) {
				t.Fatal("admission loader performed interrupted-activation recovery", err)
			}
		})
	}
}

func TestCommittedAdmissionRechecksTargetMarkerIdentityAndOrigin(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	proof, err := committedAdmission(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), f.input.TargetAPIOrigin); err != nil {
		t.Fatal("committed ticket could not bind its first actual boot origin", err)
	}
	if err := proof.ValidateStartup(context.Background(), t.TempDir(), f.input.TargetAPIOrigin); err == nil {
		t.Fatal("committed ticket admitted another profile")
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), "http://127.0.0.1:17701"); err == nil {
		t.Fatal("committed ticket admitted another API origin")
	}
	if err := os.Remove(filepath.Join(p.ProfileDirectory(), ActivationMarker)); err != nil {
		t.Fatal(err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), f.input.TargetAPIOrigin); err == nil {
		t.Fatal("committed ticket survived lost actual adoption marker")
	}
}

func TestCommittedAdmissionCannotFollowAReplacementProfileInode(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	proof, err := committedAdmission(t, p)
	if err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(p.ProfileDirectory(), ActivationMarker))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.ProfileDirectory(), p.ProfileDirectory()+"-original-owned"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.ProfileDirectory(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.ProfileDirectory(), ActivationMarker), marker, 0600); err != nil {
		t.Fatal(err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), f.input.TargetAPIOrigin); err == nil {
		t.Fatal("copied marker moved committed admission onto replacement profile inode")
	}
}

func TestFirstActivationStartupClaimRechecksRetainedOriginalOwner(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	owner := &ownerProbe{generation: f.input.Generation}
	active, err := p.ActivateNormal(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	method := reflect.ValueOf(active).MethodByName("StartupClaim")
	if !method.IsValid() {
		t.Fatal("first activation has no checked original-owner-bound startup claim")
	}
	owner.failAt = owner.calls + 1
	result := method.Call([]reflect.Value{reflect.ValueOf(context.Background())})
	if len(result) != 2 || result[1].IsNil() {
		t.Fatal("first startup claim ignored lost original-owner/final-capture authority")
	}
}

// A new legitimate committed boot may choose a different CURRENT port. It must
// not reuse first-activation MarkReady's archived origin or replay old LS data.
func TestCommittedStartupAdmissionBindsChangedCurrentOwnedPort(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	current := "http://" + listener.Addr().String()
	if current == f.input.TargetAPIOrigin {
		t.Fatal("fixture did not choose a changed current port")
	}
	before, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	proof, err := committedAdmission(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), current); err != nil {
		t.Fatal("committed restart was permanently frozen to first-import port", err)
	}
	after, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
	if err != nil || string(before) != string(after) {
		t.Fatal("changed current endpoint rewrote committed handoff/replayed old data", err)
	}
	if err := proof.ValidateStartup(context.Background(), p.ProfileDirectory(), f.input.TargetAPIOrigin); err == nil {
		t.Fatal("one already bound startup ticket moved to another listener")
	}
}

func TestFirstStartupClaimAloneCannotAdmitOrRecoverLiveActivation(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	active, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	claim, err := active.StartupClaim(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(claim)
	if err != nil {
		t.Fatal(err)
	}
	var copied ownedchild.StartupClaim
	if err := json.Unmarshal(raw, &copied); err != nil {
		t.Fatal(err)
	}
	if _, err := AdmitOwnedStartup(context.Background(), nil, copied); err == nil {
		t.Fatal("JSON startup metadata alone granted first activation")
	}
	after, err := os.ReadFile(filepath.Join(f.input.Destination, "journal.json"))
	if err != nil || string(after) != string(before) {
		t.Fatal("claim issuance/admission reset still-live normal_starting phase", err)
	}
	if err := active.Validate(context.Background()); err != nil {
		t.Fatal("readonly child admission invalidated original parent Activation", err)
	}
}
