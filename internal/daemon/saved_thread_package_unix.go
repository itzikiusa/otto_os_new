//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/spa"
)

type packageSavedCodex struct {
	life    context.Context
	plugins *spa.FirstPartyPluginUI
	options SavedThreadPackageOptions
}

func newPackageSavedThreadProvider(ctx context.Context, plugins *spa.FirstPartyPluginUI, opts SavedThreadPackageOptions) (SavedThreadProvider, error) {
	if plugins == nil || !filepath.IsAbs(opts.TempDir) || opts.PrepareCodex == nil {
		return nil, errors.New("installed Threads continuation requires a verified selection and a trusted structured transport")
	}
	return &packageSavedCodex{life: ctx, plugins: plugins, options: opts}, nil
}

func (a *packageSavedCodex) Resume(ctx context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error) {
	facts, err := savedCodexFacts(saved)
	if err != nil {
		return nil, err
	}
	selected, ok := a.plugins.ResolveActive("threads")
	if !ok || selected.Worker.Path == "" {
		return nil, continuationConflict("installed Threads worker is unavailable")
	}
	pin := selected.Worker
	plan, err := measureSavedCodexPlan(ctx, facts, func(ctx context.Context, frame []byte) ([]byte, error) {
		return callSelectedSavedPlanner(ctx, a.options.TempDir, pin, frame)
	})
	if err != nil {
		return nil, err
	}
	spec, err := a.options.PrepareCodex(ctx, saved)
	if err != nil {
		return nil, continuationConflict("structured Codex transport could not be prepared")
	}
	if !filepath.IsAbs(spec.Program) || spec.CWD != saved.CWD || spec.Version == "" {
		return nil, continuationConflict("prepared Codex transport changed the saved workspace")
	}
	authorize := func() error {
		current, ok := a.plugins.ResolveActive("threads")
		if !ok || current.Worker != pin {
			return continuationConflict("selected Threads worker changed")
		}
		return admit()
	}
	if err := authorize(); err != nil {
		return nil, err
	}

	life, cancel := context.WithCancel(a.life)
	stopStartupCancel := context.AfterFunc(ctx, cancel)
	client, err := codexapp.Open(life, codexapp.Options{Program: spec.Program, Dir: spec.CWD, Args: spec.Args, Env: spec.Environment,
		ClientName: "otto", ClientVersion: spec.Version, ExperimentalAPI: true, IncomingBuffer: 128})
	if err != nil {
		stopStartupCancel()
		cancel()
		return nil, continuationConflict("structured Codex handshake failed")
	}
	fail := func(err error) (SavedThreadConnection, error) {
		stopStartupCancel()
		cancel()
		_ = client.Close()
		return nil, err
	}
	var resumed struct {
		Thread struct {
			ID        string                `json:"id"`
			CWD       string                `json:"cwd"`
			Ephemeral bool                  `json:"ephemeral"`
			Status    struct{ Type string } `json:"status"`
		} `json:"thread"`
		Model string `json:"model"`
		CWD   string `json:"cwd"`
	}
	if err = client.CallChecked(ctx, "thread/resume", plan, &resumed, savedCodexWriteLease(authorize)); err != nil {
		return fail(savedCodexBoundaryError(err, "provider refused the saved conversation"))
	}
	thread := resumed.Thread
	// Older app-servers can omit cwd/status on this response. The approved
	// plan still fixes cwd and sandbox. Explicit drift or active state refuses.
	if thread.ID != saved.NativeThreadID || thread.Ephemeral ||
		(thread.CWD != "" && thread.CWD != saved.CWD) || (resumed.CWD != "" && resumed.CWD != saved.CWD) ||
		(saved.Model != "" && resumed.Model != saved.Model) ||
		(thread.Status.Type != "" && thread.Status.Type != "idle") {
		return fail(continuationConflict("provider did not acknowledge an idle saved conversation"))
	}
	stopStartupCancel()
	if ctx.Err() != nil {
		return fail(continuationConflict("saved conversation request was cancelled"))
	}
	return &packageSavedCodexConnection{client: client, cancel: cancel, saved: saved, plugins: a.plugins, worker: pin}, nil
}

func savedCodexWriteLease(admit func() error) func(context.Context) (func(), error) {
	return func(ctx context.Context) (func(), error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := admit(); err != nil {
			return nil, err
		}
		return func() {}, nil
	}
}

func savedCodexBoundaryError(err error, message string) error {
	var typed core.Error
	if errors.As(err, &typed) {
		return typed
	}
	return continuationConflict(message)
}

type packageSavedCodexConnection struct {
	client  *codexapp.Client
	cancel  context.CancelFunc
	saved   SavedThreadResume
	plugins *spa.FirstPartyPluginUI
	worker  spa.VerifiedFirstPartyWorker

	turnMu     sync.Mutex
	starting   bool
	activeTurn *packageSavedCodexTurn
}

type packageSavedCodexTurn struct {
	threadID, id      string
	interruptReserved bool
}

func (c *packageSavedCodexConnection) NativeThreadID() string { return c.saved.NativeThreadID }

func (c *packageSavedCodexConnection) Close() error {
	c.cancel()
	return c.client.Close()
}

func (c *packageSavedCodexConnection) authorizeTurnWrite(admit func() error) error {
	selected, ok := c.plugins.ResolveActive("threads")
	if !ok || selected.Worker != c.worker {
		return continuationConflict("selected Threads worker changed")
	}
	return admit()
}

func (c *packageSavedCodexConnection) Start(ctx context.Context, text string, admit func() error) (SavedThreadResult, error) {
	c.turnMu.Lock()
	if c.starting || c.activeTurn != nil {
		c.turnMu.Unlock()
		return nil, continuationConflict("saved Thread already has an active turn")
	}
	c.starting = true
	c.turnMu.Unlock()
	defer func() {
		c.turnMu.Lock()
		c.starting = false
		c.turnMu.Unlock()
	}()

	threadID := c.saved.NativeThreadID
	params := map[string]any{"threadId": threadID, "input": []any{map[string]any{
		"type": "text", "text": text, "text_elements": []any{},
	}}}
	if c.saved.Model != "" {
		params["model"] = c.saved.Model
	}
	if c.saved.Effort != "" {
		params["effort"] = c.saved.Effort
	}

	var started struct {
		Turn struct{ ID, Status string }
	}
	err := c.client.CallChecked(ctx, "turn/start", params, &started, savedCodexWriteLease(func() error {
		return c.authorizeTurnWrite(admit)
	}))
	if err != nil {
		return nil, savedCodexBoundaryError(err, "provider could not admit the saved Thread turn")
	}
	if started.Turn.ID == "" || len(started.Turn.ID) > 256 || started.Turn.Status != "inProgress" {
		return nil, continuationConflict("provider turn acknowledgement could not be reconciled")
	}
	turn := &packageSavedCodexTurn{threadID: threadID, id: started.Turn.ID}
	c.turnMu.Lock()
	c.activeTurn = turn
	c.turnMu.Unlock()
	return func(ctx context.Context) (string, error) {
		defer func() {
			c.turnMu.Lock()
			if c.activeTurn == turn {
				c.activeTurn = nil
			}
			c.turnMu.Unlock()
		}()
		return waitPackageSavedCodex(ctx, c.client.Incoming(), turn.threadID, turn.id)
	}, nil
}

var errSavedCodexInterruptInactive = errors.New("saved Codex turn is no longer interruptible")

func (c *packageSavedCodexConnection) Interrupt(ctx context.Context, admit func() error) (bool, error) {
	if admit == nil {
		return false, continuationConflict("saved Thread interrupt requires admission")
	}
	c.turnMu.Lock()
	turn := c.activeTurn
	if turn == nil || turn.interruptReserved {
		c.turnMu.Unlock()
		return false, nil
	}
	c.turnMu.Unlock()

	params := map[string]string{"threadId": turn.threadID, "turnId": turn.id}
	err := c.client.CallChecked(ctx, "turn/interrupt", params, nil, func(writeCtx context.Context) (func(), error) {
		c.turnMu.Lock()
		if c.activeTurn != turn || turn.interruptReserved {
			c.turnMu.Unlock()
			return nil, errSavedCodexInterruptInactive
		}
		c.turnMu.Unlock()
		if err := writeCtx.Err(); err != nil {
			return nil, err
		}
		if err := c.authorizeTurnWrite(admit); err != nil {
			return nil, err
		}

		c.turnMu.Lock()
		if c.activeTurn != turn {
			c.turnMu.Unlock()
			return nil, errSavedCodexInterruptInactive
		}
		if err := writeCtx.Err(); err != nil {
			c.turnMu.Unlock()
			return nil, err
		}
		// The sole writer holds this lease through the write attempt. Keep
		// the reservation until settlement even if delivery becomes uncertain.
		turn.interruptReserved = true
		return c.turnMu.Unlock, nil
	})
	if errors.Is(err, errSavedCodexInterruptInactive) {
		return false, nil
	}
	if err != nil {
		return false, savedCodexBoundaryError(err, "provider could not interrupt the saved Thread turn")
	}
	return true, nil
}

func waitPackageSavedCodex(ctx context.Context, incoming <-chan codexapp.Message, thread, turn string) (string, error) {
	var order []string
	output := make(map[string]*strings.Builder)
	settled := make(map[string]bool)
	count := 0
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case m, ok := <-incoming:
			if !ok {
				return "", errors.New("saved Codex transport closed")
			}
			if len(m.ID) != 0 && !bytes.Equal(m.ID, []byte("null")) {
				return "", errors.New("saved Codex turn requires unsupported interaction")
			}
			switch m.Method {
			case "item/agentMessage/delta", "item/completed", "turn/completed":
			default:
				continue
			}
			var p struct {
				ThreadID, TurnID, ItemID, Delta string
				Item                            struct{ Type, ID, Text string }
				Turn                            struct{ ID, Status string }
			}
			if err := json.Unmarshal(m.Params, &p); err != nil {
				return "", errors.New("invalid saved Codex notification")
			}
			if p.ThreadID != thread {
				continue
			}
			if m.Method == "turn/completed" {
				if p.Turn.ID != turn {
					continue
				}
				switch p.Turn.Status {
				case "completed":
					parts := make([]string, 0, len(order))
					for _, id := range order {
						parts = append(parts, output[id].String())
					}
					return strings.Join(parts, "\n\n"), nil
				case "interrupted", "cancelled":
					return "", errSavedThreadTurnInterrupted
				default:
					return "", errors.New("saved Codex turn failed")
				}
			}
			if p.TurnID != turn {
				continue
			}
			id, text := p.ItemID, p.Delta
			complete := m.Method == "item/completed"
			if complete {
				if p.Item.Type != "agentMessage" {
					return "", errors.New("saved Codex turn sent an unsupported item")
				}
				id, text = p.Item.ID, p.Item.Text
			}
			if id == "" || len(id) > 256 {
				return "", errors.New("invalid saved Codex output identity")
			}
			item := output[id]
			if item == nil {
				if len(order) >= 128 {
					return "", errors.New("saved Codex turn has too many output items")
				}
				order = append(order, id)
				item = &strings.Builder{}
				output[id] = item
			}
			if settled[id] {
				continue
			}
			if complete {
				count -= item.Len()
				item.Reset()
				settled[id] = true
			}
			if len(text) > 1024*1024-count {
				return "", errors.New("saved Codex output exceeds bound")
			}
			item.WriteString(text)
			count += len(text)
		}
	}
}
