package nativebridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/adoption"
	"otto/internal/desktop/bridge"
)

// This capability is created by Go composition from the held profile owner and
// original Wails native callback. No page, serialized receipt or boolean mints it.
// Implementations dispatch native reads onto AppKit WITHOUT coordinator locks.
type ContinuityStoreOwner interface {
	SelectedProfileIdentity() (device, inode uint64, uid uint32)
	TargetStoreIdentifier() string
	ValidateSelectedStore(context.Context, bridge.Caller) error
	ValidateSelectedView(context.Context, NativeView) error
}
type ContinuityJournal interface {
	Status(context.Context, string, string, string) (string, error)
	Begin(context.Context, string, string, string, string) error
	DataReady(context.Context, string, string, string, string, string, string) error
	Commit(context.Context, string, string, string, string) error
	Abort(context.Context, string, bool) error
}

// ContinuityNormalOwner is bound once by Go composition before native Host
// creation. It receives the actual transport-authorized document caller; no
// serialized readiness flag or page selector can construct a native admission.
type ContinuityNormalOwner interface {
	ActivateNormal(context.Context, bridge.Caller) error
	AssertNormalReady(context.Context, bridge.Caller) error
}
type ContinuityCoordinator struct {
	mu                 sync.Mutex
	host               *Host
	registry           bridge.WindowRegistryService
	store              ContinuityStoreOwner
	storeID            string
	selection          *adoption.HostSelection
	prepared           *adoption.Prepared
	journal            ContinuityJournal
	normal             ContinuityNormalOwner
	state              string
	lease              string
	writer             bridge.EventTarget
	dataReadyAttempted bool
	activating         bool
	terminal           chan struct{}
	terminalOnce       sync.Once
}

// The opaque Prepared can only come from actual Go adoption validation. Nil or
// malformed selection NEVER means ordinary no-import startup.
func NewContinuityCoordinator(prepared *adoption.Prepared, journal ContinuityJournal) (*ContinuityCoordinator, error) {
	if prepared == nil || journal == nil {
		return nil, bridge.ErrUnavailable
	}
	selected, err := prepared.ContinuitySelection()
	if err != nil {
		return nil, err
	}
	coordinator, err := newContinuityCoordinator(selected, journal)
	if err != nil {
		return nil, err
	}
	coordinator.prepared = prepared
	return coordinator, nil
}

// Explicit application-owned no-import selection preserves normal onboarding.
func NewNoContinuityCoordinator() *ContinuityCoordinator {
	return &ContinuityCoordinator{state: "none", terminal: make(chan struct{})}
}
func validDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}
func newContinuityCoordinator(s adoption.HostSelection, j ContinuityJournal) (*ContinuityCoordinator, error) {
	if j == nil || !validDigest(s.Generation) || !validDigest(s.EnvelopeSHA256) || !validDigest(s.TypedPlanSHA256) || s.ProfileIdentity.Device == 0 || s.ProfileIdentity.Inode == 0 {
		return nil, bridge.ErrUnavailable
	}
	if err := adoption.ValidateContinuitySelection(s); err != nil {
		return nil, bridge.ErrUnavailable
	}
	sum := sha256.Sum256([]byte(s.EnvelopeJSON))
	if hex.EncodeToString(sum[:]) != s.EnvelopeSHA256 {
		return nil, bridge.ErrUnavailable
	}
	var envelope struct {
		Generation string `json:"generation"`
	}
	var authority struct {
		Generation      string   `json:"generation"`
		SourceAPIOrigin string   `json:"source_api_origin"`
		TargetAPIOrigin string   `json:"target_api_origin"`
		Windows         []string `json:"windows"`
	}
	if json.Unmarshal([]byte(s.EnvelopeJSON), &envelope) != nil || json.Unmarshal(s.Authority, &authority) != nil || envelope.Generation != s.Generation || authority.Generation != s.Generation || s.SourceAPIOrigin == "" || s.TargetAPIOrigin == "" || authority.SourceAPIOrigin != s.SourceAPIOrigin || authority.TargetAPIOrigin != s.TargetAPIOrigin {
		return nil, bridge.ErrUnavailable
	}
	if s.TargetOrigin != "wails://wails" && s.TargetOrigin != "otto://app" {
		return nil, bridge.ErrUnavailable
	}
	registry := bridge.NewWindowRegistry()
	if registry.Replace(s.Registry) != nil {
		return nil, bridge.ErrUnavailable
	}
	authorityRegistry := bridge.NewWindowRegistry()
	if authorityRegistry.Replace(authority.Windows) != nil {
		return nil, bridge.ErrUnavailable
	}
	a := append([]string{}, authority.Windows...)
	b := append([]string{}, s.Registry...)
	sort.Strings(a)
	sort.Strings(b)
	if len(a) != len(b) {
		return nil, bridge.ErrUnavailable
	}
	for i := range a {
		if a[i] != b[i] {
			return nil, bridge.ErrUnavailable
		}
	}
	hasMain := false
	for _, label := range s.Registry {
		if label == "main" {
			hasMain = true
		}
	}
	if !hasMain {
		return nil, bridge.ErrUnavailable
	}
	s.Registry = append([]string{}, s.Registry...)
	s.Authority = append(json.RawMessage{}, s.Authority...)
	state, err := j.Status(context.Background(), s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256)
	if err != nil {
		return nil, err
	}
	if state != "pending" && state != "data_ready" && state != "committed" && state != "blocked" {
		return nil, bridge.ErrUnavailable
	}
	c := &ContinuityCoordinator{selection: &s, journal: j, state: state, dataReadyAttempted: state == "data_ready", terminal: make(chan struct{})}
	if state == "committed" || state == "blocked" {
		c.terminalOnce.Do(func() { close(c.terminal) })
	}
	return c, nil
}
func (c *ContinuityCoordinator) BindNormalOwner(owner ContinuityNormalOwner) error {
	if c == nil || owner == nil {
		return bridge.ErrUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.selection == nil || c.host != nil || c.normal != nil {
		return bridge.ErrUnavailable
	}
	c.normal = owner
	return nil
}
func (c *ContinuityCoordinator) normalOwner() ContinuityNormalOwner {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.normal
}
func (c *ContinuityCoordinator) bind(host *Host, registry bridge.WindowRegistryService) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.host == nil {
		c.host = host
		c.registry = registry
	}
}
func (h *Host) BindContinuityStore(owner ContinuityStoreOwner) error {
	if h.continuity == nil || owner == nil {
		return bridge.ErrUnavailable
	}
	c := h.continuity
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.host != h || c.store != nil || c.selection == nil {
		return bridge.ErrUnavailable
	}
	identifier := owner.TargetStoreIdentifier()
	if identifier == "" {
		return bridge.ErrUnavailable
	}
	c.store = owner
	c.storeID = identifier
	return nil
}
func (c *ContinuityCoordinator) caller(caller bridge.Caller) error {
	c.mu.Lock()
	host := c.host
	s := c.selection
	phase := c.state
	c.mu.Unlock()
	if host == nil || !host.transport.OwnsCaller(caller) {
		return bridge.ErrUnauthorized
	}
	if s != nil {
		if host.apiOrigin == "" || (phase != "committed" && host.apiOrigin != s.TargetAPIOrigin) {
			return bridge.ErrUnauthorized
		}
		u, e := url.Parse(caller.URL())
		if e != nil || u.Scheme+"://"+u.Host != s.TargetOrigin {
			return bridge.ErrUnauthorized
		}
	}
	return nil
}
func (c *ContinuityCoordinator) storeReady(ctx context.Context, caller bridge.Caller) error {
	c.mu.Lock()
	store := c.store
	s := c.selection
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	if store == nil {
		return bridge.ErrUnavailable
	}
	device, inode, uid := store.SelectedProfileIdentity()
	if device != s.ProfileIdentity.Device || inode != s.ProfileIdentity.Inode || uid != s.OwnerUID {
		return bridge.ErrUnauthorized
	}
	return store.ValidateSelectedStore(ctx, caller)
}
func (c *ContinuityCoordinator) validateView(ctx context.Context, view NativeView) error {
	c.mu.Lock()
	s := c.selection
	store := c.store
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	if store == nil {
		return bridge.ErrUnavailable
	}
	device, inode, uid := store.SelectedProfileIdentity()
	if device != s.ProfileIdentity.Device || inode != s.ProfileIdentity.Inode || uid != s.OwnerUID {
		return bridge.ErrUnauthorized
	}
	return store.ValidateSelectedView(ctx, view)
}
func (c *ContinuityCoordinator) registryReady(ctx context.Context, exact bool) error {
	c.mu.Lock()
	registry := c.registry
	s := c.selection
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	if registry == nil {
		return bridge.ErrUnavailable
	}
	actual, e := registry.WindowsRegistry(ctx)
	if e != nil {
		return e
	}
	valid := bridge.NewWindowRegistry()
	if valid.Replace(actual) != nil {
		return bridge.ErrUnavailable
	}
	hasMain := false
	for _, label := range actual {
		if label == "main" {
			hasMain = true
		}
	}
	if !hasMain {
		return bridge.ErrUnavailable
	}
	if !exact {
		return nil
	}
	expected := append([]string{}, s.Registry...)
	sort.Strings(actual)
	sort.Strings(expected)
	if len(actual) != len(expected) {
		return bridge.ErrUnavailable
	}
	for i := range expected {
		if actual[i] != expected[i] {
			return bridge.ErrUnavailable
		}
	}
	return nil
}
func (c *ContinuityCoordinator) statusLocked() map[string]any {
	result := map[string]any{"state": c.state}
	if c.selection != nil {
		result["generation"] = c.selection.Generation
		result["envelope_sha256"] = c.selection.EnvelopeSHA256
		result["typed_plan_sha256"] = c.selection.TypedPlanSHA256
		result["target_store_id"] = c.storeID
		if c.selection.ContinuityVersion == 2 {
			result["continuity_version"] = 2
			result["indexed_db_sha256"] = c.selection.IndexedDBSHA256
		}
	}
	return result
}
func (c *ContinuityCoordinator) blockLocked() {
	c.state = "blocked"
	c.terminalOnce.Do(func() { close(c.terminal) })
}
func (c *ContinuityCoordinator) ContinuityStatus(ctx context.Context, caller bridge.Caller) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	if state == "none" || state == "blocked" {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.statusLocked(), nil
	}
	if state == "committed" {
		if err := c.storeReady(ctx, caller); err != nil {
			return map[string]any{"state": "blocked"}, nil
		}
		owner := c.normalOwner()
		if owner == nil {
			return map[string]any{"state": "blocked"}, nil
		}
		if err := owner.AssertNormalReady(ctx, caller); err != nil {
			return map[string]any{"state": "blocked"}, nil
		}
		if err := c.caller(caller); err != nil {
			return nil, err
		}
		if err := c.storeReady(ctx, caller); err != nil {
			return map[string]any{"state": "blocked"}, nil
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.statusLocked(), nil
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return map[string]any{"state": "blocked"}, nil
	}
	if err := c.registryReady(ctx, state == "pending"); err != nil {
		return map[string]any{"state": "blocked"}, nil
	}
	if caller.Label() != "main" {
		wait, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		select {
		case <-wait.Done():
			return nil, bridge.ErrUnavailable
		case <-c.terminal:
		}
		if err := c.caller(caller); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked(), nil
}
func (c *ContinuityCoordinator) ContinuityBegin(ctx context.Context, caller bridge.Caller) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	if caller.Label() != "main" {
		return nil, bridge.ErrUnauthorized
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	phase := c.state
	c.mu.Unlock()
	if err := c.registryReady(ctx, phase == "pending"); err != nil {
		return nil, err
	}
	var ordinary *ordinarySessionApproval
	if phase == "pending" {
		var err error
		ordinary, err = c.validateOrdinarySession(ctx)
		if err != nil {
			return nil, err
		}
		if ordinary != nil {
			if err := c.caller(caller); err != nil {
				return nil, err
			}
			if err := c.storeReady(ctx, caller); err != nil {
				return nil, err
			}
			if err := c.registryReady(ctx, true); err != nil {
				return nil, err
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.selection == nil || (c.state != "pending" && c.state != "data_ready") || c.lease != "" || !caller.Valid() {
		return nil, bridge.ErrUnavailable
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	lease := hex.EncodeToString(b)
	digest := sha256.Sum256([]byte(lease))
	selected := c.selection
	// Journal.Begin in DATA_READY rotates only this fresh frame's lease hash.
	// It must not reset the phase, re-copy a database, or replay the old archive.
	if err := c.journal.Begin(ctx, selected.Generation, selected.EnvelopeSHA256, selected.TypedPlanSHA256, hex.EncodeToString(digest[:])); err != nil {
		c.blockLocked()
		return nil, err
	}
	c.lease = lease
	c.writer = caller.NativeTarget()
	result := c.statusLocked()
	result["lease"] = lease
	if c.state == "pending" {
		result["envelope_json"] = selected.EnvelopeJSON
		result["authority"] = append(json.RawMessage{}, selected.Authority...)
		if ordinary != nil {
			ordinary.Lease = lease
			ordinary.TargetStoreID = c.storeID
			result["ordinary_session"] = ordinary
		}
	}
	return result, nil
}
func (c *ContinuityCoordinator) leaseLocked(caller bridge.Caller, lease string) bool {
	return (c.state == "pending" || c.state == "data_ready") && c.lease != "" && c.lease == lease && c.writer == caller.NativeTarget() && caller.Valid()
}
func (c *ContinuityCoordinator) ContinuityAssert(ctx context.Context, caller bridge.Caller, lease string) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.leaseLocked(caller, lease) {
		return nil, bridge.ErrUnauthorized
	}
	return map[string]bool{"held": true}, nil
}
func continuityReceiptDigest(selected *adoption.HostSelection, storeID string) string {
	return adoption.TargetContinuityReceiptDigest(*selected, storeID)
}

func (c *ContinuityCoordinator) ContinuityDataReady(ctx context.Context, caller bridge.Caller, lease, digest, receipt string) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if !c.leaseLocked(caller, lease) || c.state != "pending" || c.dataReadyAttempted {
		c.mu.Unlock()
		return nil, bridge.ErrUnavailable
	}
	selected := c.selection
	if digest != selected.TypedPlanSHA256 || receipt != continuityReceiptDigest(selected, c.storeID) {
		c.mu.Unlock()
		return nil, bridge.ErrArguments
	}
	c.dataReadyAttempted = true
	storeID := c.storeID
	c.mu.Unlock()
	err := c.journal.DataReady(ctx, selected.Generation, selected.EnvelopeSHA256, selected.TypedPlanSHA256, digest, receipt, storeID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.blockLocked()
		return nil, err
	}
	if !c.leaseLocked(caller, lease) || c.state != "pending" {
		c.blockLocked()
		return nil, bridge.ErrUnauthorized
	}
	c.state = "data_ready"
	return c.statusLocked(), nil
}
func (c *ContinuityCoordinator) ContinuityCommit(ctx context.Context, caller bridge.Caller, lease, digest string) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if !c.leaseLocked(caller, lease) || c.state != "data_ready" || c.activating {
		c.mu.Unlock()
		return nil, bridge.ErrUnavailable
	}
	selected := c.selection
	if digest != selected.TypedPlanSHA256 {
		c.mu.Unlock()
		return nil, bridge.ErrArguments
	}
	c.activating = true
	c.mu.Unlock()
	// Actual child startup and native admission run without coordinator locks.
	// The leaf journal remains a file-only durable sink AFTER actual MarkReady.
	owner := c.normalOwner()
	var err error
	if owner == nil {
		err = bridge.ErrUnavailable
	} else {
		err = owner.ActivateNormal(ctx, caller)
	}
	if err == nil {
		err = c.caller(caller)
	}
	if err == nil {
		err = c.storeReady(ctx, caller)
	}
	if err == nil {
		err = owner.AssertNormalReady(ctx, caller)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		c.mu.Lock()
		held := c.leaseLocked(caller, lease) && c.state == "data_ready"
		c.mu.Unlock()
		if !held {
			err = bridge.ErrUnauthorized
		}
	}
	if err == nil {
		err = c.journal.Commit(ctx, selected.Generation, selected.EnvelopeSHA256, selected.TypedPlanSHA256, digest)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activating = false
	if err != nil {
		c.blockLocked()
		return nil, err
	}
	if !c.leaseLocked(caller, lease) || c.state != "data_ready" {
		c.blockLocked()
		return nil, bridge.ErrUnauthorized
	}
	c.state = "committed"
	c.lease = ""
	c.terminalOnce.Do(func() { close(c.terminal) })
	return c.statusLocked(), nil
}
func (c *ContinuityCoordinator) ContinuityAbort(ctx context.Context, caller bridge.Caller, lease string, rollback bool) (any, error) {
	if err := c.caller(caller); err != nil {
		return nil, err
	}
	if err := c.storeReady(ctx, caller); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.leaseLocked(caller, lease) || c.state != "pending" || c.dataReadyAttempted {
		return nil, bridge.ErrUnauthorized
	}
	s := c.selection
	err := c.journal.Abort(ctx, s.Generation, rollback)
	c.blockLocked()
	if err != nil {
		return nil, err
	}
	c.lease = ""
	return c.statusLocked(), nil
}
func (c *ContinuityCoordinator) revoked(target bridge.EventTarget) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lease != "" && c.writer == target {
		c.blockLocked()
	}
}
func (c *ContinuityCoordinator) closed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.selection != nil && c.state != "committed" {
		c.blockLocked()
	}
}

var _ bridge.ContinuityService = (*ContinuityCoordinator)(nil)
