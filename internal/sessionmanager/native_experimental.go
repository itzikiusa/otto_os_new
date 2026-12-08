package sessionmanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

const nativeQuestionProtocolVersion = "0.165.0"

// Actual installed binary qualified by Root's owned loopback native acceptance.
const nativeQuestionBinarySHA256 = "a45099154d7fb4a5ed8a56f40966a95deb938e508bab23e6985035c709e9a85a"

type nativeExperimentalProfile struct {
	inner     pty.PreparedStdio
	canonical string
	info      os.FileInfo
	digest    string
	version   string
}

func copyNativePrepared(p pty.PreparedStdio) pty.PreparedStdio {
	p.Args = append([]string(nil), p.Args...)
	p.Env = append([]string(nil), p.Env...)
	return p
}
func sameNativeExecutableInfo(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}
func (m *Manager) prepareNativeExperimental(ctx context.Context, row sessionmodel.Session, spec pty.CommandSpec) (*nativeExperimentalProfile, error) {
	var enabled bool
	if raw, ok := metadata(row.Meta)["native_experimental_api"]; ok {
		if string(raw) == "null" || json.Unmarshal(raw, &enabled) != nil {
			return nil, failure(core.Invalid, "native_experimental_api must be a boolean")
		}
	}
	if !enabled {
		return nil, nil
	}
	if !isNativeSession(row) || row.Provider != "codex" {
		return nil, failure(core.Invalid, "experimental API requires native Codex")
	}
	prepared, e := pty.PrepareStdio(spec)
	if e != nil {
		return nil, e
	}
	canonical, e := filepath.EvalSymlinks(prepared.Program)
	if e != nil {
		return nil, failure(core.Conflict, "native experimental executable is unavailable")
	}
	file, e := os.Open(canonical)
	if e != nil {
		return nil, failure(core.Conflict, "native experimental executable is unavailable")
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > 512*1024*1024 {
		return nil, failure(core.Conflict, "native experimental executable cannot be qualified")
	}
	h := sha256.New()
	if _, e = io.Copy(h, file); e != nil {
		return nil, e
	}
	after, e := file.Stat()
	if e != nil || !sameNativeExecutableInfo(info, after) {
		return nil, failure(core.Conflict, "native executable changed during qualification")
	}
	digest := hex.EncodeToString(h.Sum(nil))
	version := ""
	if m.options.NativeExperimentalQualifier != nil {
		version, e = m.options.NativeExperimentalQualifier(ctx, copyNativePrepared(prepared))
		if e != nil {
			return nil, e
		}
	} else if digest == nativeQuestionBinarySHA256 {
		version = nativeQuestionProtocolVersion
	}
	if version != nativeQuestionProtocolVersion {
		return nil, failure(core.Conflict, "this executable has no qualified native experimental protocol profile")
	}
	profile := &nativeExperimentalProfile{inner: copyNativePrepared(prepared), canonical: canonical, info: info, digest: digest, version: version}
	if e = m.validateNativeExperimental(ctx, profile); e != nil {
		return nil, e
	}
	return profile, nil
}
func (m *Manager) validateNativeExperimental(ctx context.Context, p *nativeExperimentalProfile) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if p == nil || p.version != nativeQuestionProtocolVersion {
		return failure(core.Conflict, "native experimental protocol is not qualified")
	}
	canonical, e := filepath.EvalSymlinks(p.inner.Program)
	if e != nil || canonical != p.canonical {
		return failure(core.Conflict, "native experimental executable identity changed")
	}
	info, e := os.Stat(canonical)
	if e != nil || !sameNativeExecutableInfo(p.info, info) {
		return failure(core.Conflict, "native experimental executable changed after qualification")
	}
	// Hash once per generation, compare fresh file identity on every writer and
	// immediately before launch. Do not hash a large binary for every keystroke.
	// A trusted host qualifier may impose stricter live policy; it is repeated.
	if m.options.NativeExperimentalQualifier != nil {
		version, e := m.options.NativeExperimentalQualifier(ctx, copyNativePrepared(p.inner))
		if e != nil {
			return e
		}
		if version != p.version {
			return failure(core.Conflict, "native experimental protocol qualification changed")
		}
	}
	return nil
}
