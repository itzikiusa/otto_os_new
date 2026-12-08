package browser

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

const SurfacePendingLimit = 256
const SurfaceDataPendingLimit = 255
const SurfaceTerminalLimit = 4096
const SurfaceTerminalBytes = 16 << 20

var ErrSurfaceSuperseded = errors.New("native browser surface operation superseded")
var ErrSurfaceConflict = errors.New("native browser surface request payload conflicts")
var ErrSurfaceExpired = errors.New("native browser surface command replay expired")
var ErrSurfaceBusy = errors.New("native browser surface native callback acknowledgment pending")
var ErrSurfaceSequence = errors.New("native browser surface command sequence out of order")

// No ordinary global-id operation can implement this capability. Providers
// must enforce scope and call guard before effects and after native reentry.
// The existing Darwin provider deliberately does not claim this interface yet.
type managedSurfacePlatform interface {
	surfaceCommand(context.Context, nativebridge.NativeView, bridge.EventTarget, string, string, Command, func() error) (json.RawMessage, error)
	surfaceTransition(context.Context, nativebridge.NativeView, bridge.EventTarget, string, string, string, string, string, *Rect, func() error, func() error) (json.RawMessage, error)
	surfaceEvaluate(context.Context, nativebridge.NativeView, bridge.EventTarget, string, string, string, string, func() error) (PendingEval, error)
}
type presentationRecord struct {
	begin    bridge.BrowserSurfaceBeginReceipt
	owner    bridge.Caller
	state    string
	epoch    string
	revision uint64
	sequence uint64
	retired  bool
	control  *surfaceControlOperation
	busy     *surfaceDataOperation
	native   map[chan struct{}]struct{}
	evals    map[*surfaceDataOperation]struct{}
}
type surfaceRuntime struct {
	dataPending int
	lifetimes   map[string]*presentationRecord
	pendingData map[surfaceDataKey]*surfaceDataOperation
	terminal    map[surfaceDataKey]*surfaceDataOperation
	lru         list.List
	bytes       int
	pending     int
	drained     chan struct{}
}
type surfaceControlOperation struct {
	hash       [32]byte
	revision   uint64
	epoch      string
	done       chan struct{}
	nativeDone chan struct{}
	receipt    bridge.BrowserSurfaceTransitionReceipt
	err        error
}
type surfaceDataKey struct {
	lifetime, epoch string
	sequence        uint64
}
type surfaceDataOperation struct {
	key          surfaceDataKey
	hash         [32]byte
	done         chan struct{}
	nativeDone   chan struct{}
	isEval       bool
	stop         chan struct{}
	stopOnce     sync.Once
	cancel       func()
	cancelCalled bool
	result       json.RawMessage
	err          error
	cacheBytes   int
	lru          *list.Element
}

func surfaceHash(value any) ([32]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}
func newSurfaceToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(token[:]), nil
}
func (b *Backend) surfaceCapabilities() (managedSurfacePlatform, joinedCallerResolver, error) {
	platform, ok := b.platform.(managedSurfacePlatform)
	if !ok {
		return nil, nil, nativebridge.ErrPlatform
	}
	resolver, ok := b.options.Resolver.(joinedCallerResolver)
	if !ok {
		return nil, nil, nativebridge.ErrPlatform
	}
	return platform, resolver, nil
}
func (b *Backend) surfaceOwnerLocked(caller bridge.Caller, lifetime string) (*presentationRecord, error) {
	if b.closed.Load() {
		return nil, bridge.ErrUnavailable
	}
	record := b.surfaces.lifetimes[lifetime]
	if record == nil || !record.owner.SameNativeDocument(caller) || !caller.Valid() {
		return nil, bridge.ErrUnauthorized
	}
	return record, nil
}
func (b *Backend) checkSurfaceControl(record *presentationRecord, operation *surfaceControlOperation, caller bridge.Caller) error {
	b.presentationMu.Lock()
	defer b.presentationMu.Unlock()
	if b.closed.Load() {
		return bridge.ErrUnavailable
	}
	if !record.owner.SameNativeDocument(caller) || !caller.Valid() {
		return bridge.ErrUnauthorized
	}
	if record.control != operation || record.revision != operation.revision {
		return ErrSurfaceSuperseded
	}
	return nil
}
func (b *Backend) checkSurfaceEpoch(record *presentationRecord, caller bridge.Caller, epoch string) error {
	b.presentationMu.Lock()
	defer b.presentationMu.Unlock()
	if b.closed.Load() {
		return bridge.ErrUnavailable
	}
	if !record.owner.SameNativeDocument(caller) || !caller.Valid() {
		return bridge.ErrUnauthorized
	}
	if record.retired || record.state != "resumed" || epoch == "" || record.epoch != epoch {
		return ErrSurfaceSuperseded
	}
	return nil
}
func (b *Backend) reserveSurfaceOwnerLocked(data bool) error {
	if data && b.surfaces.dataPending >= SurfaceDataPendingLimit {
		return ErrPresentationCapacity
	}
	if b.surfaces.pending >= SurfacePendingLimit {
		return ErrPresentationCapacity
	}
	if b.surfaces.pending == 0 {
		b.surfaces.drained = make(chan struct{})
	}
	b.surfaces.pending++
	if data {
		b.surfaces.dataPending++
	}
	return nil
}
func (b *Backend) releaseSurfaceOwnerLocked(data bool) {
	if data {
		b.surfaces.dataPending--
	}
	b.surfaces.pending--
	if b.surfaces.pending == 0 {
		close(b.surfaces.drained)
	}
}
func (b *Backend) surfaceNativeFinished(record *presentationRecord, done chan struct{}, data *surfaceDataOperation) {
	b.presentationMu.Lock()
	defer b.presentationMu.Unlock()
	if _, ok := record.native[done]; ok {
		delete(record.native, done)
		close(done)
	}
	if data != nil && record.busy == data {
		record.busy = nil
	}
}
func waitSurfaceControl(ctx context.Context, operation *surfaceControlOperation) (bridge.BrowserSurfaceTransitionReceipt, error) {
	select {
	case <-operation.done:
		return operation.receipt, operation.err
	case <-ctx.Done():
		return bridge.BrowserSurfaceTransitionReceipt{}, ctx.Err()
	}
}
func waitSurfaceData(ctx context.Context, operation *surfaceDataOperation) (json.RawMessage, error) {
	select {
	case <-operation.done:
		return append(json.RawMessage(nil), operation.result...), operation.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *Backend) BrowserSurfaceTransition(ctx context.Context, caller bridge.Caller, args bridge.BrowserSurfaceTransitionArgs) (bridge.BrowserSurfaceTransitionReceipt, error) {
	empty := bridge.BrowserSurfaceTransitionReceipt{}
	if err := b.ready(ctx); err != nil {
		return empty, err
	}
	platform, resolver, err := b.surfaceCapabilities()
	if err != nil {
		return empty, err
	}
	revision, err := bridge.SurfaceOrdinal(args.Revision)
	if err != nil || args.RequestID != args.Lifetime+":r:"+args.Revision {
		return empty, bridge.ErrArguments
	}
	if args.Desired != "resumed" && args.Desired != "parked" && args.Desired != "retired" {
		return empty, bridge.ErrArguments
	}
	hash, err := surfaceHash(args)
	if err != nil {
		return empty, err
	}
	b.presentationMu.Lock()
	record, err := b.surfaceOwnerLocked(caller, args.Lifetime)
	if err != nil {
		b.presentationMu.Unlock()
		return empty, err
	}
	if revision < record.revision {
		b.presentationMu.Unlock()
		return empty, ErrSurfaceSuperseded
	}
	if revision == record.revision && record.control != nil {
		operation := record.control
		if operation.hash != hash {
			b.presentationMu.Unlock()
			return empty, ErrSurfaceConflict
		}
		b.presentationMu.Unlock()
		return waitSurfaceControl(ctx, operation)
	}
	if record.retired && args.Desired != "retired" {
		b.presentationMu.Unlock()
		return empty, ErrSurfaceSuperseded
	}
	epoch := ""
	if args.Desired == "resumed" {
		epoch, err = newSurfaceToken()
		if err != nil {
			b.presentationMu.Unlock()
			return empty, err
		}
	}
	if err := b.reserveSurfaceOwnerLocked(false); err != nil {
		b.presentationMu.Unlock()
		return empty, err
	}
	operation := &surfaceControlOperation{hash: hash, revision: revision, epoch: epoch, done: make(chan struct{}), nativeDone: make(chan struct{})}
	// This fence precedes native queue entry. The original joined begin bound
	// record.owner to the actual resolver transport, so foreign numeric targets
	// cannot revoke this epoch merely by knowing a lifetime token.
	record.revision = revision
	record.control = operation
	record.epoch = ""
	record.state = map[string]string{"resumed": "resuming", "parked": "parking", "retired": "retiring"}[args.Desired]
	if args.Desired == "retired" {
		record.retired = true
	}
	drain := make([]chan struct{}, 0, len(record.native))
	for done := range record.native {
		drain = append(drain, done)
	}
	b.presentationMu.Unlock()
	go b.runSurfaceTransition(context.WithoutCancel(ctx), caller, record, operation, args, drain, platform, resolver)
	return waitSurfaceControl(ctx, operation)
}
func (b *Backend) runSurfaceTransition(ctx context.Context, caller bridge.Caller, record *presentationRecord, operation *surfaceControlOperation, args bridge.BrowserSurfaceTransitionArgs, drain []chan struct{}, platform managedSurfacePlatform, resolver joinedCallerResolver) {
	guard := func() error { return b.checkSurfaceControl(record, operation, caller) }
	// Native delegates capture this original token and activation predicate.
	// Control effects may execute while it is pending; activation cannot.
	activationGuard := func() error { return b.checkSurfaceEpoch(record, caller, operation.epoch) }
	var receipt bridge.BrowserSurfaceTransitionReceipt
	var outcome error
	defer func() {
		b.presentationMu.Lock()
		if record.control == operation && outcome != nil {
			record.state = "failed"
			record.epoch = ""
		}
		operation.receipt = receipt
		operation.err = outcome
		close(operation.done)
		b.releaseSurfaceOwnerLocked(false)
		b.presentationMu.Unlock()
	}()
	// Never wait for original callbacks under the registry lock or on AppKit.
	for _, done := range drain {
		<-done
	}
	if outcome = guard(); outcome != nil {
		return
	}
	if args.Desired == "retired" {
		b.presentationMu.Lock()
		evals := make([]*surfaceDataOperation, 0, len(record.evals))
		for evaluation := range record.evals {
			evals = append(evals, evaluation)
		}
		b.presentationMu.Unlock()
		for _, evaluation := range evals {
			b.cancelSurfaceEval(evaluation)
		}
		for _, evaluation := range evals {
			<-evaluation.done
		}
		if outcome = guard(); outcome != nil {
			return
		}
	}
	b.presentationMu.Lock()
	if record.control != operation || b.closed.Load() {
		b.presentationMu.Unlock()
		outcome = ErrSurfaceSuperseded
		return
	}
	record.native[operation.nativeDone] = struct{}{}
	b.presentationMu.Unlock()
	var inventory json.RawMessage
	outcome = resolver.WithNativeCallerJoined(ctx, caller, func(view nativebridge.NativeView) error {
		if err := guard(); err != nil {
			return err
		}
		var rect *Rect
		if args.Rect != nil {
			rect = &Rect{args.Rect.X, args.Rect.Y, args.Rect.Width, args.Rect.Height}
		}
		var err error
		inventory, err = platform.surfaceTransition(ctx, view, caller.NativeTarget(), args.Lifetime, args.Revision, args.Desired, operation.epoch, args.SelectedTab, rect, guard, activationGuard)
		if err != nil {
			return err
		}
		return guard()
	})
	// Joined return, not the callback body or transport waiter, owns this ACK.
	b.surfaceNativeFinished(record, operation.nativeDone, nil)
	if outcome != nil {
		return
	}
	if outcome = validateSurfaceInventory(inventory, args.Desired, args.SelectedTab); outcome != nil {
		return
	}
	epoch := operation.epoch
	b.presentationMu.Lock()
	defer b.presentationMu.Unlock()
	if b.closed.Load() {
		outcome = bridge.ErrUnavailable
		return
	}
	if record.control != operation || !caller.Valid() {
		outcome = ErrSurfaceSuperseded
		return
	}
	record.state = args.Desired
	record.epoch = epoch
	if args.Desired == "resumed" {
		record.sequence = 0
	}
	var active *string
	if epoch != "" {
		copy := epoch
		active = &copy
	}
	receipt = bridge.BrowserSurfaceTransitionReceipt{RequestID: args.RequestID, Lifetime: args.Lifetime, Revision: args.Revision, State: args.Desired, Epoch: active}
}

func (b *Backend) BrowserSurfaceCommand(ctx context.Context, caller bridge.Caller, args bridge.BrowserSurfaceCommandArgs) (json.RawMessage, error) {
	if err := b.ready(ctx); err != nil {
		return nil, err
	}
	platform, resolver, err := b.surfaceCapabilities()
	if err != nil {
		return nil, err
	}
	sequence, err := bridge.SurfaceOrdinal(args.Sequence)
	if err != nil || args.RequestID != args.Lifetime+":e:"+args.Epoch+":s:"+args.Sequence {
		return nil, bridge.ErrArguments
	}
	hash, err := surfaceHash(args)
	if err != nil {
		return nil, err
	}
	key := surfaceDataKey{args.Lifetime, args.Epoch, sequence}
	b.presentationMu.Lock()
	record, err := b.surfaceOwnerLocked(caller, args.Lifetime)
	if err != nil {
		b.presentationMu.Unlock()
		return nil, err
	}
	if record.retired || record.state != "resumed" || args.Epoch == "" || record.epoch != args.Epoch {
		b.presentationMu.Unlock()
		return nil, ErrSurfaceSuperseded
	}
	if sequence <= record.sequence {
		operation := b.surfaces.pendingData[key]
		if operation == nil {
			operation = b.surfaces.terminal[key]
		}
		if operation == nil {
			b.presentationMu.Unlock()
			return nil, ErrSurfaceExpired
		}
		if operation.hash != hash {
			b.presentationMu.Unlock()
			return nil, ErrSurfaceConflict
		}
		if operation.lru != nil {
			b.surfaces.lru.MoveToBack(operation.lru)
		}
		b.presentationMu.Unlock()
		return waitSurfaceData(ctx, operation)
	}
	if record.sequence == ^uint64(0) || sequence != record.sequence+1 {
		b.presentationMu.Unlock()
		return nil, ErrSurfaceSequence
	}
	if record.busy != nil {
		b.presentationMu.Unlock()
		return nil, ErrSurfaceBusy
	}
	if err := b.reserveSurfaceOwnerLocked(true); err != nil {
		b.presentationMu.Unlock()
		return nil, err
	}
	operation := &surfaceDataOperation{key: key, hash: hash, done: make(chan struct{}), nativeDone: make(chan struct{}), isEval: args.Operation == "eval", stop: make(chan struct{})}
	if b.surfaces.pendingData == nil {
		b.surfaces.pendingData = make(map[surfaceDataKey]*surfaceDataOperation)
	}
	b.surfaces.pendingData[key] = operation
	record.sequence = sequence
	record.busy = operation
	record.native[operation.nativeDone] = struct{}{}
	if operation.isEval {
		record.evals[operation] = struct{}{}
	}
	b.presentationMu.Unlock()
	go b.runSurfaceCommand(context.WithoutCancel(ctx), caller, record, operation, args, platform, resolver)
	return waitSurfaceData(ctx, operation)
}
func (b *Backend) runSurfaceCommand(ctx context.Context, caller bridge.Caller, record *presentationRecord, operation *surfaceDataOperation, args bridge.BrowserSurfaceCommandArgs, platform managedSurfacePlatform, resolver joinedCallerResolver) {
	// The guard captures only immutable epoch/owner metadata, never the replay
	// result or user JS body that a native delegate could otherwise retain.
	epoch := args.Epoch
	guard := func() error { return b.checkSurfaceEpoch(record, caller, epoch) }
	var result json.RawMessage
	var pending PendingEval
	outcome := resolver.WithNativeCallerJoined(ctx, caller, func(view nativebridge.NativeView) error {
		if err := guard(); err != nil {
			return err
		}
		if operation.isEval {
			var err error
			pending, err = platform.surfaceEvaluate(ctx, view, caller.NativeTarget(), args.Lifetime, epoch, args.ID, args.JS, guard)
			if err != nil {
				return err
			}
			return guard()
		}
		command := Command{Operation: Operation(args.Operation), ID: args.ID, URL: args.URL}
		if args.Rect != nil {
			command.Rect = Rect{args.Rect.X, args.Rect.Y, max(args.Rect.Width, 1), max(args.Rect.Height, 1)}
		}
		if command.Operation == Open || command.Operation == Navigate {
			url, err := ParseURL(command.URL)
			if err != nil {
				return err
			}
			command.URL = url
		}
		var err error
		result, err = platform.surfaceCommand(ctx, view, caller.NativeTarget(), args.Lifetime, epoch, command, guard)
		if err != nil {
			return err
		}
		return guard()
	})
	if operation.isEval {
		b.presentationMu.Lock()
		operation.cancel = pending.Cancel
		b.presentationMu.Unlock()
	}
	b.surfaceNativeFinished(record, operation.nativeDone, operation)
	if operation.isEval {
		if outcome == nil {
			outcome = b.waitSurfaceEval(operation, pending, &result)
		}
		b.cancelSurfaceEval(operation)
	}
	if outcome == nil {
		outcome = guard()
	}
	if outcome == nil && !operation.isEval {
		result = json.RawMessage(`null`)
	}
	b.finishSurfaceData(record, operation, result, outcome)
}
func (b *Backend) waitSurfaceEval(operation *surfaceDataOperation, pending PendingEval, result *json.RawMessage) error {
	if pending.Result == nil {
		return errors.New("eval callback never fired")
	}
	timer := time.NewTimer(EvalTimeout)
	defer timer.Stop()
	select {
	case response, ok := <-pending.Result:
		if !ok {
			return errors.New("eval callback never fired")
		}
		if response.Err != nil {
			return response.Err
		}
		raw, err := json.Marshal(response.Value)
		*result = raw
		return err
	case <-operation.stop:
		return errors.New("eval callback never fired")
	case <-timer.C:
		return fmt.Errorf("eval timed out after %d ms", EvalTimeout.Milliseconds())
	}
}
func (b *Backend) cancelSurfaceEval(operation *surfaceDataOperation) {
	operation.stopOnce.Do(func() { close(operation.stop) })
	b.presentationMu.Lock()
	cancel := operation.cancel
	if operation.cancelCalled {
		cancel = nil
	} else if cancel != nil {
		operation.cancelCalled = true
	}
	operation.cancel = nil
	b.presentationMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

var _ bridge.BrowserSurfaceService = (*Backend)(nil)
