// Package sftpservice owns governed SFTP HTTP requests and transfer jobs.
package sftpservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"otto/internal/sftpruntime"
	"otto/internal/sourceform"
	"otto/internal/transcript"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const HostPathRootOnly = "Only the root user can read or write files on the Otto host computer; transfer through your browser instead"

type Options struct {
	Repo      *connectionsrepo.ConnectionsRepo
	Policy    connectionshttp.Policy
	Pool      *sftpruntime.Pool
	TempDir   string
	Resolve   func(*http.Request) (auth.Context, error)
	Lifecycle context.Context
	Home      *string
	HomeSet   bool
}
type Service struct {
	o         Options
	life      context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeDone chan struct{}
	jobsMu    sync.Mutex
	jobs      map[string]*transferJob
}

func New(o Options) (*Service, error) {
	return newService(o, sftpruntime.NewPool)
}

// The private constructor keeps default pool ownership testable with a controlled
// transport; callers supplying a pool retain the same explicit injection path.
func newService(o Options, makePool func(sftpruntime.PoolOptions) *sftpruntime.Pool) (*Service, error) {
	if o.Repo == nil || o.Repo.Pool() == nil || o.Policy == nil || o.Resolve == nil {
		return nil, errors.New("SFTP requires shared connection repository, policy and credential resolver")
	}
	if o.Lifecycle == nil {
		o.Lifecycle = context.Background()
	}
	life, cancel := context.WithCancel(o.Lifecycle)
	if o.Pool == nil {
		// Work cancellation must leave the owned transport available for bounded
		// partial-file cleanup. Close joins that work before retiring the pool.
		o.Pool = makePool(sftpruntime.PoolOptions{Session: sftpruntime.Options{TempDir: o.TempDir, Lifecycle: context.WithoutCancel(life)}})
	}
	if !o.HomeSet {
		for _, key := range []string{"HOME", "USERPROFILE"} {
			if home, ok := os.LookupEnv(key); ok && utf8.ValidString(home) {
				o.Home = &home
				break
			}
		}
	} else if o.Home != nil {
		home := *o.Home
		o.Home = &home
	}
	return &Service{o: o, life: life, cancel: cancel, closeDone: make(chan struct{}), jobs: map[string]*transferJob{}}, nil
}
func (s *Service) begin(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.life.Err() != nil {
		return nil, nil, context.Canceled
	}
	s.wg.Add(1)
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.life, cancel)
	return ctx, func() { stop(); cancel(); s.wg.Done() }, nil
}
func (s *Service) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		go func() { s.wg.Wait(); s.o.Pool.Close(context.Background()); close(s.closeDone) }()
	})
	select {
	case <-s.closeDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func ParamsFor(c connectionsrepo.Connection) (sftpruntime.Params, error) {
	if c.Kind != connectionsrepo.SSH {
		return sftpruntime.Params{}, invalid("SFTP is only available for SSH connections")
	}
	var m map[string]json.RawMessage
	json.Unmarshal(c.Params, &m)
	field := func(key string) *string {
		var value string
		if json.Unmarshal(m[key], &value) != nil || value == "" {
			return nil
		}
		return &value
	}
	host := field("host")
	if host == nil {
		return sftpruntime.Params{}, invalid("connection has no host — SFTP requires an SSH host")
	}
	p := sftpruntime.Params{Host: *host, User: field("user"), Jump: field("jump"), IdentityFile: field("identity_file")}
	for _, entry := range []struct {
		key   string
		value *string
	}{{"host", host}, {"user", p.User}, {"jump", p.Jump}} {
		key, value := entry.key, entry.value
		if value != nil && (strings.HasPrefix(*value, "-") || strings.ContainsFunc(*value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })) {
			return p, invalid("sftp: param '" + key + "' must not start with '-' or contain whitespace")
		}
	}
	if raw, ok := m["port"]; ok && string(raw) != "null" {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw)
		} else if text == "" {
			return p, nil
		}
		number := strings.TrimPrefix(text, "+")
		n, e := strconv.ParseUint(number, 10, 16)
		if e != nil || n == 0 {
			return p, invalid("connection port is not a valid port number")
		}
		port := uint16(n)
		p.Port = &port
	}
	return p, nil
}
func ExpandHome(path string, home *string) (string, error) {
	if strings.HasPrefix(path, "~") && path != "~" && !strings.HasPrefix(path, "~/") {
		return "", invalid("unsupported home path " + rustdebug.Quote(path) + ": use ~/… or an absolute path")
	}
	if home == nil {
		return path, nil
	}
	if path == "~" {
		return *home, nil
	}
	if strings.HasPrefix(path, "~/") {
		return strings.TrimRight(*home, "/") + "/" + path[2:], nil
	}
	return path, nil
}
func (s *Service) checkRole(ctx context.Context, a auth.Context, c connectionsrepo.Connection, min auth.Role) error {
	enforced, e := s.o.Policy.Enforced(ctx, c.ID)
	if e != nil {
		return e
	}
	if e = s.o.Policy.Authorize(ctx, a, c, "discover"); e != nil {
		return e
	}
	cap := "view"
	if min == auth.Editor {
		cap = "edit"
	}
	if enforced {
		min = auth.Viewer
		cap = "view"
	}
	if c.WorkspaceID != nil {
		return s.o.Policy.Workspace(ctx, a, *c.WorkspaceID, min)
	}
	return s.o.Policy.Feature(ctx, a, cap)
}
func (s *Service) open(ctx context.Context, a auth.Context, id string, min auth.Role, operation string) (connectionsrepo.Connection, *sftpruntime.Lease, error) {
	c, e := s.o.Repo.Get(ctx, id)
	if e != nil {
		return c, nil, e
	}
	if e = s.checkRole(ctx, a, c, min); e != nil {
		return c, nil, e
	}
	private, _ := s.o.Policy.OwnerPrivate(ctx)
	if private {
		enforced, e := s.o.Policy.Enforced(ctx, id)
		if e != nil {
			return c, nil, e
		}
		if !enforced && !a.EffectiveUser.IsRoot && c.CreatedBy != a.EffectiveUser.ID {
			return c, nil, forbidden("connection belongs to another user")
		}
	}
	if e = s.o.Policy.Authorize(ctx, a, c, operation); e != nil {
		return c, nil, e
	}
	params, e := ParamsFor(c)
	if e != nil {
		return c, nil, e
	}
	lease, e := s.o.Pool.Acquire(a.EffectiveUser.ID, id, params)
	return c, lease, e
}
func (s *Service) hostRoot(ctx context.Context, a auth.Context) error {
	u, e := identity.New(s.o.Repo.Pool()).Get(ctx, a.EffectiveUser.ID)
	if e != nil {
		return e
	}
	if !u.IsRoot || u.Disabled {
		return forbidden(HostPathRootOnly)
	}
	return nil
}

var schemas = map[string]httpjson.Schema{
	"transfers": {Name: "SftpTransferReq", Fields: []httpjson.Field{{Name: "direction", Kind: httpjson.String, Required: true}, {Name: "local_path", Kind: httpjson.String, Required: true}, {Name: "remote_path", Kind: httpjson.String, Required: true}, {Name: "timeout_secs", Kind: httpjson.Uint64, Nullable: true, Default: true}}},
	"download":  {Name: "SftpDownloadReq", Fields: []httpjson.Field{{Name: "remote_path", Kind: httpjson.String, Required: true}, {Name: "local_path", Kind: httpjson.String, Required: true}}},
	"upload":    {Name: "SftpUploadReq", Fields: []httpjson.Field{{Name: "local_path", Kind: httpjson.String, Required: true}, {Name: "remote_path", Kind: httpjson.String, Required: true}}},
	"mkdir":     {Name: "SftpMkdirReq", Fields: []httpjson.Field{{Name: "path", Kind: httpjson.String, Required: true}}},
	"remove":    {Name: "SftpRemoveReq", Fields: []httpjson.Field{{Name: "path", Kind: httpjson.String, Required: true}, {Name: "dir", Kind: httpjson.Bool, Default: true}}},
	"rename":    {Name: "SftpRenameReq", Fields: []httpjson.Field{{Name: "from", Kind: httpjson.String, Required: true}, {Name: "to", Kind: httpjson.String, Required: true}}},
}

func queryPath(raw string) (string, error) {
	value := ""
	seen := false
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		key, v, _ := strings.Cut(pair, "=")
		if sourceform.DecodeComponent(key) == "path" {
			if seen {
				return "", errors.New("Failed to deserialize query string: duplicate field `path`")
			}
			seen = true
			value = sourceform.DecodeComponent(v)
		}
	}
	return value, nil
}
func queryOverwrite(raw string) (bool, error) {
	value := false
	seen := false
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		key, v, _ := strings.Cut(pair, "=")
		if sourceform.DecodeComponent(key) == "overwrite" {
			if seen {
				return false, errors.New("Failed to deserialize query string: duplicate field `overwrite`")
			}
			seen = true
			decoded := sourceform.DecodeComponent(v)
			if decoded != "true" && decoded != "false" {
				return false, errors.New("Failed to deserialize query string: provided string was not `true` or `false`")
			}
			value = decoded == "true"
		}
	}
	return value, nil
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	body, e := json.Marshal(value)
	if e != nil {
		status = 500
		body = []byte(`{"error":"internal error"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		w.Write(body)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	write(w, r, status, value)
}
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/"), "/")
	if (len(parts) != 4 && !(len(parts) == 6 && parts[3] == "transfers" && parts[4] != "" && parts[5] == "cancel")) || parts[0] != "connections" || parts[1] == "" || parts[2] != "sftp" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	id, action := parts[1], parts[3]
	cancelID := ""
	if len(parts) == 6 {
		action = "cancel"
		cancelID = parts[4]
	}
	read := action == "list" || action == "read" || action == "transfers" && (r.Method == "GET" || r.Method == "HEAD")
	_, mutation := schemas[action]
	if !read && !mutation && action != "cancel" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	allow := "POST"
	allowed := r.Method == "POST"
	if action == "transfers" {
		allow = "GET,HEAD,POST"
		allowed = allowed || r.Method == "GET" || r.Method == "HEAD"
	}
	if read && action != "transfers" {
		allow = "GET,HEAD"
		allowed = r.Method == "GET" || r.Method == "HEAD"
	}
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	ctx, done, e := s.begin(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	defer done()
	r = r.WithContext(ctx)
	a, e := s.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return
	}
	cap := "edit"
	if read {
		cap = "view"
	}
	enforced, e := s.o.Policy.Enforced(ctx, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if enforced {
		cap = "view"
	}
	if e = s.o.Policy.Feature(ctx, a, cap); e != nil {
		problem(w, r, e)
		return
	}

	// Source feature_guard reads the raw URI resource segment above; Path<Id>
	// then decodes each captured segment once, preserving encoded slash IDs and
	// rejecting invalid UTF-8 before query/body or handler-only operations.
	id, e = url.PathUnescape(id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	if action == "cancel" {
		cancelID, e = url.PathUnescape(cancelID)
		if e != nil || !utf8.ValidString(cancelID) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `transfer_id`")
			return
		}
	}
	path := ""
	var body map[string]json.RawMessage
	if action == "cancel" {
		e = s.cancelTransfer(a.EffectiveUser.ID, id, cancelID)
		if e != nil {
			problem(w, r, e)
		} else {
			w.WriteHeader(204)
		}
		return
	}
	if action == "transfers" && read {
		var list []Transfer
		list, e = s.listTransfers(ctx, a, id)
		if e != nil {
			problem(w, r, e)
		} else {
			write(w, r, 200, list)
		}
		return
	}
	overwrite := false
	if read {
		path, e = queryPath(r.URL.RawQuery)
		if e != nil {
			httpjson.Text(w, 400, e.Error())
			return
		}
	} else {
		if action == "transfers" {
			overwrite, e = queryOverwrite(r.URL.RawQuery)
			if e != nil {
				httpjson.Text(w, 400, e.Error())
				return
			}
		}
		var ok bool
		body, ok = httpjson.Decode(w, r, schemas[action])
		if !ok {
			return
		}
	}
	if action == "transfers" {
		snapshot, e := s.startTransfer(ctx, a, id, body, overwrite)
		if e != nil {
			problem(w, r, e)
		} else {
			write(w, r, 202, snapshot)
		}
		return
	}
	if action == "upload" || action == "download" {
		if e = s.hostRoot(ctx, a); e != nil {
			problem(w, r, e)
			return
		}
	}
	role := auth.Editor
	op := "sftp_write"
	if read {
		role = auth.Viewer
		op = "sftp_read"
	}
	if action == "download" {
		op = "sftp_read"
	}
	c, lease, e := s.open(ctx, a, id, role, op)
	if e != nil {
		problem(w, r, e)
		return
	}
	defer lease.Release()
	session := lease.Session
	field := func(key string) string {
		v := httpjson.StringField(body, key)
		if v == nil {
			return ""
		}
		return *v
	}
	switch action {
	case "list":
		if path == "" {
			path, e = session.Pwd(ctx)
		}
		if e == nil {
			var entries []sftpruntime.Entry
			var cut bool
			entries, cut, e = session.ListCapped(ctx, path, sftpruntime.MaxListEntries)
			if e == nil {
				e = s.o.Policy.Authorize(ctx, a, c, "sftp_read")
			}
			if e == nil {
				write(w, r, 200, struct {
					Path      string              `json:"path"`
					Entries   []sftpruntime.Entry `json:"entries"`
					Truncated bool                `json:"truncated,omitempty"`
				}{path, entries, cut})
				return
			}
		}
	case "read":
		if path == "" {
			e = invalid("'path' is required")
			break
		}
		var text string
		var cut bool
		text, cut, e = s.preview(ctx, session, path)
		if e == nil {
			e = s.o.Policy.Authorize(ctx, a, c, "sftp_read")
		}
		if e == nil {
			write(w, r, 200, struct {
				Text      string `json:"text"`
				Truncated bool   `json:"truncated"`
			}{text, cut})
			return
		}
	case "mkdir":
		e = session.Mkdir(ctx, field("path"))
	case "remove":
		dir := httpjson.BoolField(body, "dir")
		if dir != nil && *dir {
			e = session.Rmdir(ctx, field("path"))
		} else {
			e = session.Remove(ctx, field("path"))
		}
	case "rename":
		e = session.Rename(ctx, field("from"), field("to"))
	case "upload":
		var local string
		local, e = ExpandHome(field("local_path"), s.o.Home)
		if e == nil {
			e = session.Upload(ctx, local, field("remote_path"))
		}
	case "download":
		var local string
		local, e = ExpandHome(field("local_path"), s.o.Home)
		if e != nil {
			break
		}
		if info, statErr := os.Stat(local); statErr == nil && info.IsDir() {
			base := remoteBase(field("remote_path"))
			if base == "" {
				base = "download"
			}
			local = transcript.JoinPath(local, base)
		} else if parent := transcript.ParentPath(local); parent != nil && *parent != "" {
			if dirErr := os.MkdirAll(*parent, 0755); dirErr != nil {
				e = invalid("create local dir: " + dirErr.Error())
				break
			}
		}
		e = session.Download(ctx, field("remote_path"), local)
		if e == nil {
			var size uint64
			if info, statErr := os.Stat(local); statErr == nil {
				size = uint64(info.Size())
			}
			write(w, r, 200, struct {
				LocalPath string `json:"local_path"`
				Bytes     uint64 `json:"bytes"`
			}{local, size})
			return
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(200)
}
func remoteBase(path string) string {
	parts := strings.Split(path, "/")
	last := ""
	for _, p := range parts {
		if p != "" && p != "." {
			last = p
		}
	}
	if last == ".." {
		return ""
	}
	return last
}
func (s *Service) preview(ctx context.Context, session *sftpruntime.Session, remote string) (string, bool, error) {
	dir, e := os.MkdirTemp(s.o.TempDir, "otto-sftp-read-")
	if e != nil {
		return "", false, core.Error{Kind: core.Internal, Detail: "create temp dir: " + e.Error()}
	}
	defer os.RemoveAll(dir)
	local := filepath.Join(dir, "file")
	cut := false
	if size, probeErr := session.FileSize(ctx, remote); probeErr == nil && size <= sftpruntime.ReadCap {
		e = session.Download(ctx, remote, local)
	} else {
		cut, e = session.DownloadPrefix(ctx, remote, local, sftpruntime.ReadCap)
	}
	if e != nil {
		return "", false, e
	}
	f, e := os.Open(local)
	if e != nil {
		return "", false, invalid("read file: " + e.Error())
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return "", false, invalid("read file: " + e.Error())
	}
	raw, e := io.ReadAll(io.LimitReader(f, sftpruntime.ReadCap))
	if e != nil {
		return "", false, invalid("read file: " + e.Error())
	}
	return rustutf8.Lossy(bytes.Clone(raw)), cut || info.Size() > sftpruntime.ReadCap, nil
}
