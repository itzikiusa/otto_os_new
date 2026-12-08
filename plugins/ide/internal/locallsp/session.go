package locallsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const maxPending = 32

var ErrSessionClosed = errors.New("language server session closed")

type Position struct {
	Line      uint32 `json:"line"`
	Character uint32 `json:"character"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("LSP error %d: %s", e.Code, e.Message) }

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type workspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// Session owns one local language server and its read-only editor queries.
// One session is never shared across host authorization identities.
type Session struct {
	ctx           context.Context
	cancel        context.CancelFunc
	done          chan struct{}
	outgoing      chan []byte
	notifications chan Notification
	project       string
	folder        workspaceFolder
	lang          string
	goSettings    *GoSettings
	initResult    json.RawMessage

	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan rpcMessage
	exitErr error
}

// StartGo launches the authorized gopls binary and completes LSP initialization.
// The lifetime is owned by the caller; individual queries have independent contexts.
func StartGo(ctx context.Context, lease GoLease) (*Session, error) {
	plan, err := PlanGo(lease)
	if err != nil {
		return nil, err
	}
	return startLocal(ctx, plan.LocalLaunch, "go", &plan.Settings)
}

// StartCpp launches an authorized local clangd session for C and C++ documents.
func StartCpp(ctx context.Context, lease LocalLease) (*Session, error) {
	plan, err := PlanCpp(lease)
	if err != nil {
		return nil, err
	}
	return startLocal(ctx, plan, "cpp", nil)
}

func startLocal(ctx context.Context, plan LocalLaunch, lang string, goSettings *GoSettings) (*Session, error) {
	life, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(life, plan.Executable, plan.Args...)
	cmd.Dir = plan.Root
	cmd.Env = plan.Env
	cmd.WaitDelay = time.Second
	ownProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	session := &Session{ctx: life, cancel: cancel, done: make(chan struct{}), outgoing: make(chan []byte, maxPending),
		notifications: make(chan Notification, 64), project: plan.ProjectRoot, pending: make(map[uint64]chan rpcMessage),
		folder: workspaceFolder{URI: fileURI(plan.Root), Name: filepath.Base(plan.Root)}, lang: lang, goSettings: goSettings}
	go session.serve(cmd, stdin, stdout)
	if err := session.initialize(ctx, plan.Root); err != nil {
		cancel()
		<-session.done
		return nil, err
	}
	return session, nil
}

func (s *Session) initialize(ctx context.Context, root string) error {
	params := map[string]any{
		"processId": os.Getpid(), "rootUri": s.folder.URI, "rootPath": root,
		"workspaceFolders": []workspaceFolder{s.folder},
		"capabilities": map[string]any{
			"workspace": map[string]bool{"configuration": true, "workspaceFolders": true},
			"general":   map[string][]string{"positionEncodings": {"utf-16"}},
			"textDocument": map[string]any{
				"hover":      map[string][]string{"contentFormat": {"markdown", "plaintext"}},
				"completion": map[string]any{"completionItem": map[string]bool{"snippetSupport": true}},
			},
		},
	}
	if s.goSettings != nil {
		params["initializationOptions"] = s.goSettings
	}
	result, err := s.call(ctx, "initialize", params)
	if err != nil {
		return err
	}
	if !json.Valid(result) || len(result) == 0 || result[0] != '{' {
		return errors.New("language server returned invalid initialization capabilities")
	}
	s.initResult = result
	return s.notify(ctx, "initialized", struct{}{})
}

// InitializationResult returns the language server's original capabilities.
func (s *Session) InitializationResult() json.RawMessage {
	return append(json.RawMessage{}, s.initResult...)
}

// Notifications is the bounded stream of server-side LSP notifications.
func (s *Session) Notifications() <-chan Notification { return s.notifications }

func (s *Session) serve(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.ReadCloser) {
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-s.ctx.Done():
				return
			case body := <-s.outgoing:
				if err := WriteMessage(stdin, body); err != nil {
					s.cancel()
					return
				}
			}
		}
	}()
	err := s.read(bufio.NewReader(stdout))
	s.cancel()
	_ = stdin.Close()
	_ = stdout.Close()
	waitErr := cmd.Wait()
	<-writerDone
	if err == nil || errors.Is(err, io.EOF) {
		err = waitErr
	}
	s.exitErr = err
	close(s.notifications)
	close(s.done)
}

func (s *Session) read(stdout *bufio.Reader) error {
	for {
		body, err := ReadMessage(stdout)
		if err != nil {
			return err
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil || msg.JSONRPC != "2.0" {
			return errors.New("language server returned an invalid JSON-RPC frame")
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 && string(msg.ID) != "null" {
				if err := s.respond(msg); err != nil {
					return err
				}
			} else {
				select {
				case s.notifications <- Notification{JSONRPC: msg.JSONRPC, Method: msg.Method, Params: msg.Params}:
				default:
				}
			}
			continue
		}
		id, err := strconv.ParseUint(string(msg.ID), 10, 64)
		if err != nil {
			continue
		}
		s.mu.Lock()
		pending := s.pending[id]
		delete(s.pending, id)
		s.mu.Unlock()
		if pending != nil {
			pending <- msg
		}
	}
}

func (s *Session) respond(msg rpcMessage) error {
	response := map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil}
	switch msg.Method {
	case "workspace/configuration":
		var params struct {
			Items []struct{ Section string } `json:"items"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		items := make([]any, len(params.Items))
		for index, item := range params.Items {
			if s.goSettings != nil && (item.Section == "gopls" || item.Section == "") {
				items[index] = s.goSettings
			}
		}
		response["result"] = items
	case "workspace/workspaceFolders":
		response["result"] = []workspaceFolder{s.folder}
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability":
	default:
		delete(response, "result")
		response["error"] = RPCError{Code: -32601, Message: "Unsupported language server request"}
	}
	body, err := marshalFrame(response)
	if err != nil {
		return err
	}
	select {
	case <-s.ctx.Done():
		return ErrSessionClosed
	case s.outgoing <- body:
		return nil
	default:
		// The reader must continue draining stdout while the peer reads stdin.
		return errors.New("language server response queue is full")
	}
}

func (s *Session) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.pending) >= maxPending {
		s.mu.Unlock()
		return nil, errors.New("language server request limit reached")
	}
	s.nextID++
	id := s.nextID
	pending := make(chan rpcMessage, 1)
	s.pending[id] = pending
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	if err := s.send(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case msg := <-pending:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if msg.Error != nil {
			return nil, msg.Error
		}
		if msg.Result == nil {
			return nil, errors.New("language server reply lacks a result")
		}
		return msg.Result, nil
	case <-ctx.Done():
		s.cancelRequest(id)
		return nil, ctx.Err()
	case <-s.done:
		return nil, errors.Join(ErrSessionClosed, s.exitErr)
	}
}

func (s *Session) cancelRequest(id uint64) {
	message := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":%d}}`, id))
	select {
	case s.outgoing <- message:
	case <-s.ctx.Done():
	default:
		// An unresponsive writer cannot deliver the cancellation. Retire it.
		s.cancel()
	}
}

func (s *Session) notify(ctx context.Context, method string, params any) error {
	return s.send(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (s *Session) send(ctx context.Context, message any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.ctx.Err() != nil {
		return ErrSessionClosed
	}
	body, err := marshalFrame(message)
	if err != nil {
		return err
	}
	select {
	case s.outgoing <- body:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return ErrSessionClosed
	}
}

func marshalFrame(message any) ([]byte, error) {
	body, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxBodyBytes {
		return nil, errors.New("LSP message exceeds 16 MiB")
	}
	return body, nil
}

// Close cancels outstanding requests and waits for the owned server to be reaped.
func (s *Session) Close(ctx context.Context) error {
	s.cancel()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func fileURI(path string) string {
	converted := filepath.ToSlash(path)
	if len(converted) > 0 && converted[0] != '/' {
		converted = "/" + converted
	}
	return (&url.URL{Scheme: "file", Path: converted}).String()
}
