package nativebridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"otto/internal/adoption"
	"otto/internal/desktop/bridge"
	"strings"
	"testing"
)

// Explicit private unit owner; this is not actual OS/native qualification.
type continuityReadyFixture struct{}

func (continuityReadyFixture) ActivateNormal(context.Context, bridge.Caller) error    { return nil }
func (continuityReadyFixture) AssertNormalReady(context.Context, bridge.Caller) error { return nil }

type continuityJournalFixture struct {
	state      string
	failCommit bool
	events     []string
}

func (j *continuityJournalFixture) Status(context.Context, string, string, string) (string, error) {
	if j.state == "writing" {
		return "blocked", nil
	}
	return j.state, nil
}
func (j *continuityJournalFixture) Begin(_ context.Context, _ string, _ string, _ string, leaseHash string) error {
	if len(leaseHash) != 64 {
		return errors.New("leasehash")
	}
	j.events = append(j.events, "begin")
	if j.state != "data_ready" {
		j.state = "writing"
	}
	return nil
}
func (j *continuityJournalFixture) DataReady(_ context.Context, _ string, _ string, _ string, _ string, receipt, store string) error {
	if len(receipt) != 64 || store == "" {
		return errors.New("datareadybinding")
	}
	j.events = append(j.events, "data_ready")
	j.state = "data_ready"
	return nil
}
func (j *continuityJournalFixture) Commit(context.Context, string, string, string, string) error {
	j.events = append(j.events, "commit")
	if j.failCommit {
		return errors.New("syntheticjournal")
	}
	j.state = "committed"
	return nil
}
func (j *continuityJournalFixture) Abort(_ context.Context, _ string, complete bool) error {
	j.events = append(j.events, "abort")
	j.state = "blocked"
	return nil
}

type continuityStoreFixture struct {
	valid bool
	uid   uint32
}

func (s *continuityStoreFixture) TargetStoreIdentifier() string {
	return "12345678-1234-4234-8234-123456789abc"
}
func (s *continuityStoreFixture) SelectedProfileIdentity() (uint64, uint64, uint32) {
	return 10, 20, s.uid
}
func (s *continuityStoreFixture) ValidateSelectedStore(context.Context, bridge.Caller) error {
	if !s.valid {
		return bridge.ErrUnavailable
	}
	return nil
}
func (s *continuityStoreFixture) ValidateSelectedView(context.Context, NativeView) error {
	if !s.valid {
		return bridge.ErrUnavailable
	}
	return nil
}
func continuityFixture(t *testing.T, state string) (*Host, *ContinuityCoordinator, *bridge.WindowRegistry, *continuityJournalFixture, *continuityStoreFixture, NativeMessage, adoption.HostSelection) {
	t.Helper()
	generation := strings.Repeat("a", 64)
	envelope := `{"generation":"` + generation + `","records":[]}`
	sum := sha256.Sum256([]byte(envelope))
	plan := sha256.Sum256([]byte("otto-continuity-records-v1\x00"))
	selected := adoption.HostSelection{Generation: generation, EnvelopeSHA256: hex.EncodeToString(sum[:]), TypedPlanSHA256: hex.EncodeToString(plan[:]), EnvelopeJSON: envelope, Authority: json.RawMessage(`{"generation":"` + generation + `","windows":["main","w2"],"source_api_origin":"http://127.0.0.1:7700","target_api_origin":"http://127.0.0.1:17700"}`), SourceOrigin: "tauri://localhost", TargetOrigin: "wails://wails", SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700", Registry: []string{"main", "w2"}, OwnerUID: 123, ProfileIdentity: adoption.ProfileIdentity{Device: 10, Inode: 20}}
	journal := &continuityJournalFixture{state: state}
	coordinator, e := newContinuityCoordinator(selected, journal)
	if e != nil {
		t.Fatal(e)
	}
	if e = coordinator.BindNormalOwner(continuityReadyFixture{}); e != nil {
		t.Fatal(e)
	}
	registry := bridge.NewWindowRegistry()
	host := newHost(bridge.Services{Continuity: coordinator, Windows: registry}, nil)
	host.apiOrigin = selected.TargetAPIOrigin
	store := &continuityStoreFixture{valid: true, uid: 123}
	if e = host.BindContinuityStore(store); e != nil {
		t.Fatal(e)
	}
	target, e := host.register(910, "main", "wails://wails")
	if e != nil {
		t.Fatal(e)
	}
	frame := NativeMessage{ViewID: 910, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	return host, coordinator, registry, journal, store, frame, selected
}
func continuityCall(h *Host, f NativeMessage, command string, args map[string]any) Response {
	if args == nil {
		args = map[string]any{}
	}
	body, _ := json.Marshal(map[string]any{"id": "synthetic", "command": command, "args": args})
	return h.request(context.Background(), f, body)
}
func continuityObject(t *testing.T, response Response) map[string]any {
	t.Helper()
	if response.Error != nil {
		t.Fatal(*response.Error)
	}
	var v map[string]any
	if e := json.Unmarshal(response.Result, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestProductionContinuityCoordinatorRequiresActualRegistryAndStoreBeforeLease(t *testing.T) {
	h, _, registry, journal, store, f, _ := continuityFixture(t, "pending")
	if v := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); v["state"] != "blocked" {
		t.Fatal(v)
	}
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("unreadyregistry admitted")
	}
	if len(journal.events) != 0 {
		t.Fatal(journal.events)
	}
	if e := registry.Replace([]string{"main", "w2"}); e != nil {
		t.Fatal(e)
	}
	store.uid = 999
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("wrongprofileowner admitted")
	}
	store.uid = 123
	store.valid = false
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("loststoreproof admitted")
	}
}
func continuityReadyArgs(s adoption.HostSelection, lease string) map[string]any {
	receipt := `{"version":1,"generation":"` + s.Generation + `","envelope_sha256":"` + s.EnvelopeSHA256 + `","typed_plan_sha256":"` + s.TypedPlanSHA256 + `","target_store_id":"12345678-1234-4234-8234-123456789abc"}`
	digest := sha256.Sum256([]byte(receipt))
	return map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256, "receipt_digest": hex.EncodeToString(digest[:])}
}
func TestProductionContinuityCoordinatorRejectsPageSelectorsForeignFrameAndWrongDigest(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	if continuityCall(h, f, "continuity_begin", map[string]any{"path": "/untrusted"}).Error == nil {
		t.Fatal("pagepath accepted")
	}
	begin := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))
	lease := begin["lease"].(string)
	target, e := h.register(911, "w2", "wails://wails")
	if e != nil {
		t.Fatal(e)
	}
	foreign := f
	foreign.ViewID = 911
	foreign.Generation = target.Generation
	if continuityCall(h, foreign, "continuity_assert", map[string]any{"lease": lease}).Error == nil {
		t.Fatal("foreignwriter accepted")
	}
	if continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": strings.Repeat("b", 64)}).Error == nil {
		t.Fatal("wrongdigest committed")
	}
	if len(journal.events) != 1 {
		t.Fatal(journal.events)
	}
	ready := continuityObject(t, continuityCall(h, f, "continuity_data_ready", continuityReadyArgs(s, lease)))
	if ready["state"] != "data_ready" {
		t.Fatal(ready)
	}
	committed := continuityObject(t, continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}))
	if committed["state"] != "committed" {
		t.Fatal(committed)
	}
	if v := continuityObject(t, continuityCall(h, foreign, "continuity_status", nil)); v["state"] != "committed" {
		t.Fatal(v)
	}
}
func TestProductionContinuityCoordinatorNavigationRevokesLeaseAndKeepsGenerationBlocked(t *testing.T) {
	h, _, registry, _, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	next, e := h.documentReady(f)
	if e != nil {
		t.Fatal(e)
	}
	if continuityCall(h, f, "continuity_assert", map[string]any{"lease": lease}).Error == nil {
		t.Fatal("oldframe survived")
	}
	f.Generation = next.Generation
	if v := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); v["state"] != "blocked" {
		t.Fatal(v)
	}
}
func TestProductionContinuityCoordinatorPrematureCommitAllowsPreDataReadyRollbackButNeverAppRelease(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	journal.failCommit = true
	if continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}).Error == nil {
		t.Fatal("failedreceipt succeeded")
	}
	if v := continuityObject(t, continuityCall(h, f, "continuity_assert", map[string]any{"lease": lease})); v["held"] != true {
		t.Fatal(v)
	}
	v := continuityObject(t, continuityCall(h, f, "continuity_abort", map[string]any{"lease": lease, "rollback_complete": true}))
	if v["state"] != "blocked" {
		t.Fatal(v)
	}
}
func TestProductionContinuityCoordinatorCommittedRestartDoesNotBeginAgain(t *testing.T) {
	h, _, _, journal, _, f, _ := continuityFixture(t, "committed")
	v := continuityObject(t, continuityCall(h, f, "continuity_status", nil))
	if v["state"] != "committed" {
		t.Fatal(v)
	}
	if len(journal.events) != 0 {
		t.Fatal(journal.events)
	}
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("committedgeneration reapplied")
	}
}
func TestProductionContinuityCoordinatorExplicitNoImportAndNilSelectedDiffer(t *testing.T) {
	if _, e := NewContinuityCoordinator(nil, nil); e == nil {
		t.Fatal("nilselection became none")
	}
	coordinator := NewNoContinuityCoordinator()
	h := newHost(bridge.Services{Continuity: coordinator}, nil)
	target, e := h.register(920, "main", "wails://wails")
	if e != nil {
		t.Fatal(e)
	}
	f := NativeMessage{ViewID: 920, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	if v := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); v["state"] != "none" {
		t.Fatal(v)
	}
}

func TestProductionContinuityCoordinatorCannotAdoptToInventedOrChangedBackendOrigin(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	h.apiOrigin = "http://127.0.0.1:18888"
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("selected namespace did not match actual owned daemon")
	}
	if len(journal.events) != 0 {
		t.Fatal("origin mismatch began journal")
	}
}
func TestProductionContinuityCoordinatorAuthorityOriginsMustMatchHostSelection(t *testing.T) {
	_, _, _, _, _, _, s := continuityFixture(t, "pending")
	s.Authority = json.RawMessage(`{"generation":"` + s.Generation + `","windows":["main","w2"],"source_api_origin":"http://127.0.0.1:7700","target_api_origin":"http://127.0.0.1:18888"}`)
	if _, err := newContinuityCoordinator(s, &continuityJournalFixture{state: "pending"}); err == nil {
		t.Fatal("changed authority origin accepted")
	}
}

func TestProductionContinuityCoordinatorDataReadyStartupFailureRetainsDurablePhaseAndRefusesAbort(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	ready := continuityObject(t, continuityCall(h, f, "continuity_data_ready", continuityReadyArgs(s, lease)))
	if ready["state"] != "data_ready" {
		t.Fatal(ready)
	}
	journal.failCommit = true
	if continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}).Error == nil {
		t.Fatal("startup failure became ready")
	}
	if journal.state != "data_ready" {
		t.Fatal("new-generation state lost", journal.state)
	}
	if continuityCall(h, f, "continuity_abort", map[string]any{"lease": lease, "rollback_complete": true}).Error == nil {
		t.Fatal("post-DataReady rollback admitted")
	}
	for _, event := range journal.events {
		if event == "abort" {
			t.Fatal("durable DataReady was aborted")
		}
	}
}
func TestProductionContinuityCoordinatorDataReadyRestartRotatesOnlyLeaseAndNeverReturnsArchive(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "data_ready")
	_ = registry.Replace([]string{"main"}) // User closed a secondary in the NEW recovery generation.
	begun := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))
	if begun["state"] != "data_ready" || journal.state != "data_ready" {
		t.Fatal(begun, journal.state)
	}
	if _, ok := begun["envelope_json"]; ok {
		t.Fatal("resume offered archive replay")
	}
	if _, ok := begun["authority"]; ok {
		t.Fatal("resume unnecessarily exposed old private records")
	}
	lease := begun["lease"].(string)
	committed := continuityObject(t, continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}))
	if committed["state"] != "committed" {
		t.Fatal(committed)
	}
}
func TestProductionContinuityCoordinatorDataReadyRejectsWrongTargetReceipt(t *testing.T) {
	h, _, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)
	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	args := continuityReadyArgs(s, lease)
	args["receipt_digest"] = strings.Repeat("c", 64)
	if continuityCall(h, f, "continuity_data_ready", args).Error == nil {
		t.Fatal("wrong target receipt admitted")
	}
	if journal.state != "writing" {
		t.Fatal(journal.state)
	}
	if response := continuityCall(h, f, "continuity_abort", map[string]any{"lease": lease, "rollback_complete": true}); response.Error != nil {
		t.Fatal("known pre-DataReady rejection lost rollback", *response.Error)
	}
}
func TestProductionContinuityCoordinatorCommittedRestartAcceptsActualConfiguredEndpointChange(t *testing.T) {
	h, _, _, _, _, f, _ := continuityFixture(t, "committed")
	h.apiOrigin = "http://127.0.0.1:18888"
	if v := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); v["state"] != "committed" {
		t.Fatal(v)
	}
}
func TestProductionContinuityCoordinatorCopiedAuthorityWindowScopeMustMatchNativeRegistry(t *testing.T) {
	_, _, _, _, _, _, s := continuityFixture(t, "pending")
	s.Authority = json.RawMessage(`{"generation":"` + s.Generation + `","windows":["main","w9"],"source_api_origin":"http://127.0.0.1:7700","target_api_origin":"http://127.0.0.1:17700"}`)
	if _, err := newContinuityCoordinator(s, &continuityJournalFixture{state: "pending"}); err == nil {
		t.Fatal("copied window scope invented outside selected registry")
	}
}
