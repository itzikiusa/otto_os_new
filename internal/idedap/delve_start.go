package idedap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// DelveGoBuildFilename is the fixed binary name in the chooser-owned session directory.
const DelveGoBuildFilename = "go-debug-program"

var ErrDelveAlreadyStarted = errors.New("local Delve startup already attempted")

// DelveLaunchPlan holds host-authorized canonical paths, not HTTP request
// paths. The session owner resolves the program and breakpoint sources
// against its authorized local project and checks protected paths first.
type DelveLaunchPlan struct {
	Root, Program, CWD string
	// BuiltGoDirectory is issued only by the host worker lease, never the route.
	BuiltGoDirectory string
	Args             []string
	Env              map[string]string
	Breakpoints      []DelveBreakpoint
}

type DelveBreakpoint struct {
	Path         string `json:"-"`
	Line         uint32 `json:"line"`
	Condition    string `json:"condition,omitempty"`
	HitCondition string `json:"hitCondition,omitempty"`
	LogMessage   string `json:"logMessage,omitempty"`
}

type DelveStartupResult struct {
	Capabilities json.RawMessage
	Breakpoints  []DelveBreakpointResult
}

type DelveBreakpointResult struct {
	Path     string
	Response Message
}

// StartLocalDelve runs the first local Delve handshake on a fresh Peer whose
// Serve is running. It consumes notices until it returns. The same reducer
// should then resume reading Notices. The reducer must not block or wait for
// another DAP reply. On failure or cancellation the owner closes its worker
// transport, including when closure is needed to release an in-flight write.
func (p *Peer) StartLocalDelve(ctx context.Context, plan DelveLaunchPlan, onEvent func(Message)) (DelveStartupResult, error) {
	var result DelveStartupResult
	byPath, err := delveBreakpointGroups(plan)
	if err != nil {
		return result, err
	}
	if onEvent == nil {
		return result, errors.New("local Delve needs a startup event reducer")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	p.mu.Lock()
	if p.delveStarted || p.seq != 0 {
		p.mu.Unlock()
		return result, ErrDelveAlreadyStarted
	}
	p.delveStarted = true
	p.mu.Unlock()

	start := delveStartup{peer: p, notices: p.Notices(), onEvent: onEvent}
	defer func() { abandonDelveReply(start.launch) }()
	init, err := start.request(ctx, "initialize", map[string]any{
		"adapterID": "dlv-dap", "linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path",
		"supportsMemoryReferences": true,
	})
	if err != nil {
		return result, err
	}
	if err := requireDelveSuccess(init, "initialize"); err != nil {
		return result, err
	}
	var capabilities struct {
		ConfigurationDone bool `json:"supportsConfigurationDoneRequest"`
	}
	if len(init.Body) != 0 && json.Unmarshal(init.Body, &capabilities) != nil {
		return result, errors.New("invalid Delve capabilities response")
	}
	result.Capabilities = init.Body
	args, env := plan.Args, plan.Env
	if args == nil {
		args = []string{}
	}
	if env == nil {
		env = map[string]string{}
	}
	program := plan.Program
	if plan.BuiltGoDirectory != "" {
		program = filepath.Join(plan.BuiltGoDirectory, DelveGoBuildFilename)
	}
	start.launch, err = p.Send(ctx, "launch", map[string]any{
		"mode": "exec", "program": program, "cwd": plan.CWD, "args": args, "env": env,
	})
	if err != nil {
		return result, fmt.Errorf("send Delve launch: %w", err)
	}
	start.launchSent = true
	if _, err := start.wait(ctx, nil, true); err != nil {
		return result, err
	}
	for _, path := range slices.Sorted(maps.Keys(byPath)) {
		reply, err := start.request(ctx, "setBreakpoints", map[string]any{
			"source": map[string]string{"path": path}, "breakpoints": byPath[path],
		})
		if err != nil {
			return result, err
		}
		// A DAP refusal is still a valid breakpoint binding result.
		result.Breakpoints = append(result.Breakpoints, DelveBreakpointResult{Path: path, Response: reply})
	}
	if capabilities.ConfigurationDone {
		config, err := start.request(ctx, "configurationDone", struct{}{})
		if err != nil {
			return result, err
		}
		if err := requireDelveSuccess(config, "configurationDone"); err != nil {
			return result, err
		}
	}
	if _, err := start.wait(ctx, nil, false); err != nil {
		return result, err
	}
	return result, nil
}

func delveBreakpointGroups(plan DelveLaunchPlan) (map[string][]DelveBreakpoint, error) {
	isCanonicalLocal := func(path string) bool {
		return filepath.IsAbs(path) && filepath.Clean(path) == path
	}
	inside := func(path string, allowRoot bool) bool {
		if !isCanonicalLocal(path) {
			return false
		}
		rel, err := filepath.Rel(plan.Root, path)
		return err == nil && filepath.IsLocal(rel) && (allowRoot || rel != ".")
	}
	if !isCanonicalLocal(plan.Root) || !inside(plan.Program, false) || !inside(plan.CWD, true) {
		return nil, errors.New("Delve program and cwd must be inside the authorized local project")
	}
	if plan.BuiltGoDirectory != "" && (!strings.HasSuffix(plan.Program, ".go") || !isCanonicalLocal(plan.BuiltGoDirectory) ||
		!strings.HasPrefix(filepath.Base(plan.BuiltGoDirectory), "otto-dlv-")) {
		return nil, errors.New("invalid host Go Debug artifact directory")
	}
	groups := make(map[string][]DelveBreakpoint)
	for _, bp := range plan.Breakpoints {
		if bp.Line == 0 || !inside(bp.Path, false) {
			return nil, errors.New("Delve breakpoint needs a rooted source and a positive line")
		}
		groups[bp.Path] = append(groups[bp.Path], bp)
	}
	return groups, nil
}

type delveStartup struct {
	peer          *Peer
	notices       <-chan Message
	onEvent       func(Message)
	initialized   bool
	launchSent    bool
	launch        *Reply
	launchIOError error
}

func (s *delveStartup) request(ctx context.Context, command string, args any) (Message, error) {
	if err := s.pollLaunch(); err != nil {
		return Message{}, err
	}
	reply, err := s.peer.Send(ctx, command, args)
	if err != nil {
		if primary := s.pollLaunch(); primary != nil {
			return Message{}, primary
		}
		return Message{}, fmt.Errorf("send DAP %s: %w", command, err)
	}
	defer abandonDelveReply(reply)
	return s.wait(ctx, reply, false)
}

func (s *delveStartup) wait(ctx context.Context, request *Reply, needInitialized bool) (Message, error) {
	var requested <-chan struct{}
	if request != nil {
		requested = request.ready
	}
	for {
		if err := ctx.Err(); err != nil {
			return Message{}, err
		}
		if err := s.pollLaunch(); err != nil {
			return Message{}, err
		}
		if needInitialized && s.initialized {
			return Message{}, nil
		}
		if request == nil && !needInitialized && s.launch == nil {
			return Message{}, s.launchIOError
		}
		if needInitialized && s.notices == nil {
			if s.launchIOError != nil {
				return Message{}, s.launchIOError
			}
			return Message{}, io.ErrUnexpectedEOF
		}

		var launchReady <-chan struct{}
		if s.launch != nil {
			launchReady = s.launch.ready
		}
		select {
		case <-ctx.Done():
			return Message{}, ctx.Err()
		case <-launchReady:
			// A ready rejection takes precedence before any more configuration.
		case <-requested:
			if err := s.pollLaunch(); err != nil {
				return Message{}, err
			}
			return request.message, request.err
		case notice, open := <-s.notices:
			if !open {
				s.notices = nil
				continue
			}
			if notice.Type == "request" {
				if err := s.peer.RejectReverse(ctx, notice); err != nil {
					return Message{}, err
				}
				continue
			}
			if notice.Event == "initialized" {
				if !s.launchSent {
					return Message{}, errors.New("Delve initialized before launch")
				}
				s.initialized = true
			}
			s.onEvent(notice)
		}
	}
}

func (s *delveStartup) pollLaunch() error {
	if s.launch == nil {
		return nil
	}
	select {
	case <-s.launch.ready:
		reply := s.launch
		s.launch = nil
		if reply.err != nil {
			// A transport EOF should not mask an actual response to the
			// current configuration request that arrived before the EOF.
			s.launchIOError = reply.err
			return nil
		}
		if *reply.message.Success {
			return nil
		}
		if reply.message.Error != "" {
			return errors.New(reply.message.Error)
		}
		return errors.New("Debug target launch failed")
	default:
		return nil
	}
}

func requireDelveSuccess(message Message, command string) error {
	if *message.Success {
		return nil
	}
	if message.Error == "" {
		return fmt.Errorf("%s failed", command)
	}
	return fmt.Errorf("%s failed: %s", command, message.Error)
}

func abandonDelveReply(reply *Reply) {
	if reply == nil {
		return
	}
	select {
	case <-reply.ready:
		return
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = reply.Await(ctx)
}
