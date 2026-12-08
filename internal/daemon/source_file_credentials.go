package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/adoption"
	"otto/internal/adoptionqualify"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"path/filepath"
	"sort"
	"sync/atomic"
	"syscall"
)

var errInactiveFileCredentials = errors.New("pinned source-selected file credentials could not be verified")

type InactiveFileCredentialAssessment struct {
	InactiveCredentialAssessment
	PlaintextSHA             string            `json:"plaintext_sha256"`
	PlaintextEntries         int               `json:"plaintext_entries"`
	NativeCalls              int64             `json:"native_calls"`
	SourceSelectedMode       string            `json:"source_selected_mode"`
	SourceSelectors          map[string]string `json:"source_selectors"`
	SourceSelectorSHA        string            `json:"source_selector_sha256"`
	SourceGenerationSHA      string            `json:"source_generation_sha256"`
	SourceGenerationVerified bool              `json:"source_generation_verified"`
}
type fileCaptureProof struct {
	Version             int    `json:"format_version"`
	Generation          string `json:"generation"`
	DatabaseSHA         string `json:"database_sha256"`
	PlaintextSHA        string `json:"plaintext_sha256"`
	SelectorSHA         string `json:"source_selector_sha256"`
	SourceGenerationSHA string `json:"source_generation_sha256"`
	Verified            bool   `json:"source_generation_verified"`
	SelectedMode        string `json:"source_selected_mode"`
}
type fileAssessmentNoNative struct{ calls atomic.Int64 }

func (b *fileAssessmentNoNative) Get(string, string) (string, bool, error) {
	b.calls.Add(1)
	return "", false, errInactiveFileCredentials
}
func (b *fileAssessmentNoNative) Add(string, string, string) (bool, error) {
	b.calls.Add(1)
	return false, errInactiveFileCredentials
}
func (b *fileAssessmentNoNative) Set(string, string, string) error {
	b.calls.Add(1)
	return errInactiveFileCredentials
}
func (b *fileAssessmentNoNative) Delete(string, string) error {
	b.calls.Add(1)
	return errInactiveFileCredentials
}
func fileAssessmentSHA(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func readFileAssessmentRegular(path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errInactiveFileCredentials
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil || real != path {
		return nil, errInactiveFileCredentials
	}
	before, e := os.Lstat(path)
	if e != nil {
		return nil, errInactiveFileCredentials
	}
	st, ok := before.Sys().(*syscall.Stat_t)
	if !ok || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 || before.Size() > limit {
		return nil, errInactiveFileCredentials
	}
	fd, e := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, errInactiveFileCredentials
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	held, e := file.Stat()
	if e != nil || !os.SameFile(before, held) {
		return nil, errInactiveFileCredentials
	}
	raw, e := io.ReadAll(io.LimitReader(file, limit+1))
	if e != nil || int64(len(raw)) > limit {
		return nil, errInactiveFileCredentials
	}
	after, e := os.Lstat(path)
	final, fe := file.Stat()
	if e != nil || fe != nil || !os.SameFile(before, after) || !os.SameFile(before, final) || before.Mode() != after.Mode() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || before.Mode() != final.Mode() || before.Size() != final.Size() || !before.ModTime().Equal(final.ModTime()) {
		clear(raw)
		return nil, errInactiveFileCredentials
	}
	return raw, nil
}
func fileAssessmentDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	raw, e := hex.DecodeString(s)
	return e == nil && hex.EncodeToString(raw) == s
}
func readFileAssessmentPin(pin adoption.PinnedFile) ([]byte, error) {
	if !fileAssessmentDigest(pin.SHA256) {
		return nil, errInactiveFileCredentials
	}
	raw, e := readFileAssessmentRegular(pin.Path, 8<<20)
	if e != nil || fileAssessmentSHA(raw) != pin.SHA256 {
		clear(raw)
		return nil, errInactiveFileCredentials
	}
	return raw, nil
}

// File mode is admitted only by exact pinned source selectors plus a separately
// generation-checked private capture. It is never a fallback from native failure.
func AssessInactiveFileCredentials(ctx context.Context, snapshot *adoptionqualify.Snapshot, selectorPin, capturePin adoption.PinnedFile) (InactiveFileCredentialAssessment, error) {
	var report InactiveFileCredentialAssessment
	if ctx == nil || snapshot == nil {
		return report, errInactiveFileCredentials
	}
	selectorsRaw, e := readFileAssessmentPin(selectorPin)
	if e != nil {
		return report, errInactiveFileCredentials
	}
	defer clear(selectorsRaw)
	captureRaw, e := readFileAssessmentPin(capturePin)
	if e != nil {
		return report, errInactiveFileCredentials
	}
	defer clear(captureRaw)
	var selected struct {
		Selectors map[string]string `json:"selectors"`
	}
	var capture fileCaptureProof
	if json.Unmarshal(selectorsRaw, &selected) != nil || json.Unmarshal(captureRaw, &capture) != nil || len(selected.Selectors) != 2 || selected.Selectors["OTTO_SECRETS"] != "file" || selected.Selectors["OTTO_SECRETS_ALLOW_PLAINTEXT"] != "1" || capture.Version != 1 || capture.Generation != snapshot.Generation() || capture.DatabaseSHA != snapshot.DatabaseSHA256() || capture.SelectorSHA != selectorPin.SHA256 || !fileAssessmentDigest(capture.SourceGenerationSHA) || !fileAssessmentDigest(capture.PlaintextSHA) || !capture.Verified || capture.SelectedMode != "file" {
		return report, errInactiveFileCredentials
	}
	backend := &fileAssessmentNoNative{}
	e = snapshot.WithReadOnly(ctx, func(db *sql.DB) error {
		dir := snapshot.ProfileDirectory()
		// Normal constructor would sweep interrupted wipe residue. Reject it BEFORE
		// construction, retaining this qualifier's read-only scope.
		if _, e := os.Lstat(filepath.Join(dir, secrets.WipingFile)); !os.IsNotExist(e) {
			return errInactiveFileCredentials
		}
		path := filepath.Join(dir, secrets.PlaintextFile)
		raw, e := readFileAssessmentRegular(path, 64<<20)
		if e != nil {
			return errInactiveFileCredentials
		}
		defer clear(raw)
		if fileAssessmentSHA(raw) != capture.PlaintextSHA {
			return errInactiveFileCredentials
		}
		values, e := serdejson.ParseStringMap(raw)
		if e != nil {
			return errInactiveFileCredentials
		}
		defer func() {
			for k := range values {
				delete(values, k)
			}
		}()
		refs, direct, embedded, e := adoptionqualify.CollectSecretReferences(ctx, db)
		if e != nil {
			return errInactiveFileCredentials
		}
		var accounts int
		if db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&accounts) != nil {
			return errInactiveFileCredentials
		}
		normal, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, backend)
		if control.Status().Mode != secrets.Plaintext {
			return errInactiveFileCredentials
		}
		if _, _, e := normal.Get("otto.inactive-file-assessment-probe"); e != nil {
			return errInactiveFileCredentials
		}
		union := map[string]struct{}{}
		for k := range values {
			union[k] = struct{}{}
		}
		for _, k := range refs {
			union[k] = struct{}{}
		}
		ordered := make([]string, 0, len(union))
		for k := range union {
			ordered = append(ordered, k)
		}
		sort.Strings(ordered)
		for _, k := range ordered {
			if ctx.Err() != nil {
				return errInactiveFileCredentials
			}
			expected, required := values[k]
			if !required {
				return errInactiveFileCredentials
			}
			actual, ok, e := normal.Get(k)
			if e != nil || !ok || actual != expected {
				return errInactiveFileCredentials
			}
		}
		final, e := readFileAssessmentRegular(path, 64<<20)
		if e != nil {
			return errInactiveFileCredentials
		}
		defer clear(final)
		if !bytes.Equal(raw, final) || backend.calls.Load() != 0 {
			return errInactiveFileCredentials
		}
		if _, e := os.Lstat(filepath.Join(dir, secrets.WipingFile)); !os.IsNotExist(e) {
			return errInactiveFileCredentials
		}
		for _, pin := range []adoption.PinnedFile{selectorPin, capturePin} {
			p, e := readFileAssessmentPin(pin)
			clear(p)
			if e != nil {
				return errInactiveFileCredentials
			}
		}
		refRaw, e := json.Marshal(ordered)
		if e != nil {
			return errInactiveFileCredentials
		}
		report = InactiveFileCredentialAssessment{InactiveCredentialAssessment: InactiveCredentialAssessment{FormatVersion: 1, Generation: snapshot.Generation(), DatabaseSHA256: snapshot.DatabaseSHA256(), Mode: "plaintext", NormalDefaultConstructor: true, References: len(ordered), Resolved: len(ordered), Accounts: accounts, DirectOccurrences: direct, EmbeddedOccurrences: embedded, ReferenceScope: "unique pinned source file entries plus fixed SQL direct and API embedded references; provider files and feature execution excluded", ReferenceSetSHA256: fileAssessmentSHA(refRaw)}, PlaintextSHA: capture.PlaintextSHA, PlaintextEntries: len(values), NativeCalls: backend.calls.Load(), SourceSelectedMode: "file", SourceSelectors: map[string]string{"OTTO_SECRETS": "file", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}, SourceSelectorSHA: selectorPin.SHA256, SourceGenerationSHA: capture.SourceGenerationSHA, SourceGenerationVerified: true}
		return nil
	})
	if e != nil {
		return InactiveFileCredentialAssessment{}, errInactiveFileCredentials
	}
	return report, nil
}
