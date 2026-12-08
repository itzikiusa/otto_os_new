// Package sessionmcp owns agent MCP launch configuration and per-session
// credentials. The session manager owns process execution and activation leases.
package sessionmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/rusthash"
	"otto/internal/serdejson"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const EnvExecScript = `set -a; . "$0"; set +a; exec "$@"`
const BrowserServer = "otto-browser"
const OttoServer = "otto"
const ClientToolTimeoutSeconds = 960
const UserServerToolTimeoutSeconds = 600
const managedKey = "ottoManagedServers"

type ServerSpec struct {
	Name, Command string
	Args          []string
	Env           map[string]string
}
type ServerSource interface {
	EnabledServers(context.Context, string) ([]ServerSpec, error)
}
type ToolsServer struct {
	Command string
	Args    []string
	Env     map[string]string
}
type ManagedConfig struct {
	Browser     bool
	UserServers *[]ServerSpec
	OttoTools   *ToolsServer
}

func DefaultConfig() ManagedConfig { v := []ServerSpec{}; return ManagedConfig{UserServers: &v} }

type LauncherOptions struct {
	TempDir    string
	LookupEnv  func(string) (string, bool)
	Executable func() (string, error)
}
type Launchers struct {
	temp   string
	lookup func(string) (string, bool)
	exe    func() (string, error)
}

func NewLaunchers(o LauncherOptions) *Launchers {
	if o.TempDir == "" {
		o.TempDir = os.TempDir()
	}
	if o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	if o.Executable == nil {
		o.Executable = os.Executable
	}
	return &Launchers{temp: o.TempDir, lookup: o.LookupEnv, exe: o.Executable}
}
func (l *Launchers) BrowserCommand() (string, []string) {
	if v, ok := l.lookup("OTTO_BROWSER_MCP"); ok {
		if a, e := splitWords(v); e == nil && len(a) > 0 {
			return a[0], a[1:]
		}
	}
	if p, e := l.exe(); e == nil {
		v := filepath.Join(filepath.Dir(p), "loom-mcp-browser")
		if st, e := os.Stat(v); e == nil && st.Mode().IsRegular() {
			return v, []string{}
		}
	}
	path, hasPath := l.lookup("PATH")
	var pathDirs []string
	if hasPath {
		pathDirs = strings.Split(path, ":")
	}
	for _, d := range pathDirs {
		v := filepath.Join(d, "loom-mcp-browser")
		if st, e := os.Stat(v); e == nil && st.Mode().IsRegular() {
			return v, []string{}
		}
	}
	return "npx", []string{"-y", "@playwright/mcp@0.0.82"}
}
func reserved(s string) bool { return s == OttoServer || s == BrowserServer }
func shellName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range []byte(s) {
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}
func validEnv(m map[string]string) bool {
	for k := range m {
		if !shellName(k) {
			return false
		}
	}
	return true
}
func launcherSuffix(s string) string {
	var b strings.Builder
	for _, c := range s {
		if b.Len() == 64 {
			break
		}
		if c < 128 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return fmt.Sprintf("%s-%08x.env", b.String(), uint32(rusthash.HashString(s)))
}
func (l *Launchers) launcherEnvPath(cwd, name string) string {
	return filepath.Join(l.temp, "otto-mcp", fmt.Sprintf("launch-%016x.%s", rusthash.HashString(cwd), launcherSuffix(name)))
}
func writeAtomic(path string, b []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%d.tmp", filepath.Base(path), os.Getpid()))
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(tmp, path)
	}
	if e != nil {
		_ = removeFile(tmp)
	}
	return e
}
func writeEnv(path string, env map[string]string) error {
	if !validEnv(env) {
		return errors.New("invalid shell environment key")
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "='" + strings.ReplaceAll(env[k], "'", "'\\''") + "'\n")
	}
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := path + fmt.Sprintf(".%d.tmp", os.Getpid())
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if e = f.Chmod(0600); e == nil {
		_, e = f.WriteString(b.String())
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(tmp, path)
	}
	if e != nil {
		_ = removeFile(tmp)
	}
	return e
}
func (l *Launchers) viaEnv(cwd string, s ServerSpec) (string, []string, bool) {
	path := l.launcherEnvPath(cwd, s.Name)
	if len(s.Env) == 0 {
		_ = removeFile(path)
		return s.Command, s.Args, true
	}
	if !validEnv(s.Env) || writeEnv(path, s.Env) != nil {
		return "", nil, false
	}
	args := []string{"-c", EnvExecScript, path, s.Command}
	args = append(args, s.Args...)
	return "/bin/sh", args, true
}
func readDoc(path string) (map[string]any, error) {
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if e != nil {
		return nil, e
	}
	if !utf8.Valid(b) {
		return nil, errors.New("launcher is not UTF-8")
	}
	if strings.TrimSpace(string(b)) == "" {
		return map[string]any{}, nil
	}
	if _, e = serdejson.ParseValue(b); e != nil {
		return nil, e
	}
	var doc map[string]any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if e = d.Decode(&doc); e != nil {
		return nil, e
	}
	if doc == nil {
		return nil, errors.New("launcher is not an object")
	}
	return doc, nil
}
func writeDoc(path string, doc map[string]any) error {
	b, e := json.MarshalIndent(doc, "", "  ")
	if e != nil {
		return e
	}
	return writeAtomic(path, b)
}
func names(v any) ([]string, bool) {
	a, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := []string{}
	for _, v := range a {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out, true
}
func contains(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}
func (l *Launchers) Reconcile(ctx context.Context, cwd string, cfg ManagedConfig) ([]string, error) {
	return l.reconcileJSON(ctx, cwd, filepath.Join(cwd, ".mcp.json"), cfg)
}
func (l *Launchers) ReconcileAGY(ctx context.Context, cwd string, cfg ManagedConfig) ([]string, error) {
	return l.reconcileJSON(ctx, cwd, filepath.Join(cwd, ".agents", "mcp_config.json"), cfg)
}
func (l *Launchers) reconcileJSON(ctx context.Context, cwd, path string, cfg ManagedConfig) ([]string, error) {
	lease, e := lockCWD(ctx, cwd)
	if e != nil {
		return nil, e
	}
	defer lease.Release()
	desired := map[string]any{}
	ordered := []string{}
	add := func(n, p string, a []string) {
		if a == nil {
			a = []string{}
		}
		desired[n] = map[string]any{"command": p, "args": a}
		ordered = append(ordered, n)
	}
	if cfg.Browser {
		p, a := l.BrowserCommand()
		add(BrowserServer, p, a)
	}
	if cfg.OttoTools != nil {
		add(OttoServer, cfg.OttoTools.Command, cfg.OttoTools.Args)
	}
	if cfg.UserServers != nil {
		for _, s := range *cfg.UserServers {
			if reserved(s.Name) {
				continue
			}
			if p, a, ok := l.viaEnv(cwd, s); ok {
				add(s.Name, p, a)
			}
		}
	}
	if len(ordered) == 0 {
		if _, e = os.Stat(path); errors.Is(e, os.ErrNotExist) {
			return []string{}, nil
		}
	}
	doc, e := readDoc(path)
	if e != nil {
		return nil, e
	}
	prior, marked := names(doc[managedKey])
	if !marked {
		if m, ok := doc["mcpServers"].(map[string]any); ok {
			for n := range m {
				if reserved(n) || contains(ordered, n) {
					prior = append(prior, n)
				}
			}
			sort.Strings(prior)
		}
	}
	managed := append([]string{}, ordered...)
	if cfg.UserServers == nil {
		for _, n := range prior {
			if !reserved(n) && !contains(managed, n) {
				managed = append(managed, n)
			}
		}
	}
	m, ok := doc["mcpServers"].(map[string]any)
	if _, exists := doc["mcpServers"]; exists && !ok {
		return nil, errors.New("mcpServers is not an object")
	}
	if m == nil {
		m = map[string]any{}
		doc["mcpServers"] = m
	}
	for _, n := range prior {
		if !contains(managed, n) {
			delete(m, n)
			if !reserved(n) {
				_ = removeFile(l.launcherEnvPath(cwd, n))
			}
		}
	}
	kept := []string{}
	for _, n := range managed {
		if _, exists := m[n]; exists || contains(ordered, n) {
			kept = append(kept, n)
		}
	}
	for n, v := range desired {
		m[n] = v
	}
	if len(kept) == 0 {
		delete(doc, managedKey)
	} else {
		doc[managedKey] = kept
	}
	if e = writeDoc(path, doc); e != nil {
		return nil, e
	}
	excludeLauncherArtifacts(cwd)
	return kept, nil
}

// Rust remove_file never removes a directory, including an empty one. Go's
// os.Remove does, so check the entry itself (symlinks remain removable).
func removeFile(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if st.IsDir() {
		return &os.PathError{Op: "remove", Path: path, Err: errors.New("is a directory")}
	}
	return os.Remove(path)
}
