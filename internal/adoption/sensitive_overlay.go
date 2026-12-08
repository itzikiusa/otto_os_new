package adoption

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
)

// SensitiveOverlaySelection explicitly authorizes an already captured private
// raw-store overlay. It grants neither activation nor access to live providers.
type SensitiveOverlaySelection struct {
	Directory  string
	Manifest   PinnedFile
	Categories []string
}

type sensitiveOverlayProof struct {
	Version      int    `json:"format_version"`
	Mode         string `json:"mode"`
	Validation   bool   `json:"validation_only"`
	Ready        bool   `json:"ready_for_adoption"`
	Stable       bool   `json:"source_generation_stable"`
	Source       string `json:"source"`
	OwnerUID     uint32 `json:"owner_uid"`
	BaseProfile  string `json:"base_profile"`
	BaseIdentity struct {
		Device uint64 `json:"device"`
		Inode  uint64 `json:"inode"`
	} `json:"base_profile_identity"`
	BaseManifest     string            `json:"base_manifest_sha256"`
	BaseDatabase     string            `json:"base_database_sha256"`
	SecretGeneration json.RawMessage   `json:"secret_source_generation"`
	Categories       []string          `json:"categories"`
	Files            map[string]string `json:"captured_file_sha256"`
	Modes            map[string]uint32 `json:"captured_file_modes"`
	Directories      map[string]uint32 `json:"captured_directory_modes"`
}

type qualifiedSensitiveOverlay struct {
	selection    SensitiveOverlaySelection
	proof        sensitiveOverlayProof
	raw          []byte
	root         os.FileInfo
	all, payload map[string]string
}

func sameSensitiveJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 || bytes.Equal(bytes.TrimSpace(a), []byte("null")) || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return false
	}
	var left, right any
	for _, pair := range []struct {
		raw   []byte
		value *any
	}{{a, &left}, {b, &right}} {
		decoder := json.NewDecoder(bytes.NewReader(pair.raw))
		decoder.UseNumber()
		if decoder.Decode(pair.value) != nil {
			return false
		}
	}
	return reflect.DeepEqual(left, right)
}

func sensitiveCategories(values []string) (map[string]bool, error) {
	result := map[string]bool{}
	for _, value := range values {
		if result[value] {
			return nil, errRecovery
		}
		switch value {
		case "provider-accounts", "tls", "kube", "profile-context":
		default:
			return nil, errRecovery
		}
		result[value] = true
	}
	if len(result) == 0 {
		return nil, errRecovery
	}
	return result, nil
}

// This validates capture entry names only. Paths INSIDE raw configuration are
// preserved; inherited external workspace/SSH/provider access is not narrowed.
func sensitivePayloadPath(relative string, directory bool, categories map[string]bool) bool {
	if relative == "." {
		return directory
	}
	if relative == "" || strings.ContainsRune(relative, '\x00') || filepath.IsAbs(relative) || filepath.ToSlash(filepath.Clean(relative)) != relative || strings.HasPrefix(relative, "../") {
		return false
	}
	parts := strings.Split(relative, "/")
	for _, part := range parts {
		switch part {
		case ".git", "node_modules", "target", "__pycache__", ".cache", "cache", "logs", "tmp", "temp", "bin", "worktrees", "pty-holders", "sockets", "secrets.json", "secrets.json.wiping":
			return false
		}
		for _, suffix := range []string{".lock", ".pid", ".sock", ".socket", ".log", ".tmp", ".partial", "-wal", "-shm", "-journal"} {
			if strings.HasSuffix(strings.ToLower(part), suffix) {
				return false
			}
		}
	}
	if parts[0] == "kube" && len(parts) > 1 && parts[1] == "tokens" {
		return false
	}
	switch parts[0] {
	case "provider-accounts", "tls", "kube":
		return categories[parts[0]] && (len(parts) > 1 || directory)
	case ".claude":
		return categories["profile-context"] && (len(parts) > 1 || directory)
	case ".mcp.json", "CLAUDE.md", "AGENTS.md":
		return categories["profile-context"] && len(parts) == 1 && !directory
	}
	return false
}

func sensitiveMarker(raw []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 7 {
		return false
	}
	for _, name := range []string{"validation_only", "schedulers_enabled", "session_adoption_enabled", "resume_enabled", "plugin_execution_enabled", "outbound_connections_enabled", "keychain_access_performed"} {
		var value bool
		if fields[name] == nil || bytes.Equal(bytes.TrimSpace(fields[name]), []byte("null")) || json.Unmarshal(fields[name], &value) != nil || value != (name == "validation_only") {
			return false
		}
	}
	return true
}

func (q *qualifiedSensitiveOverlay) baseIdentity(in Inputs) error {
	info, err := privateInfo(in.SourceProfile, in.OwnerUID, true)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || uint64(st.Dev) != q.proof.BaseIdentity.Device || uint64(st.Ino) != q.proof.BaseIdentity.Inode {
		return errRecovery
	}
	return nil
}

func selectSensitiveOverlay(ctx context.Context, in Inputs, source, native map[string]string, baseRaw []byte) (*qualifiedSensitiveOverlay, error) {
	if in.SensitiveOverlay == nil {
		return nil, nil
	}
	selection := *in.SensitiveOverlay
	selection.Categories = append([]string(nil), selection.Categories...)
	if err := canonicalPath(selection.Directory); err != nil {
		return nil, err
	}
	for _, other := range []string{in.SourceProfile, in.NativeDirectory, in.Destination} {
		if isWithin(selection.Directory, other) || isWithin(other, selection.Directory) {
			return nil, errRecovery
		}
	}
	if selection.Manifest.Path != filepath.Join(selection.Directory, "migration-manifest.json") {
		return nil, errRecovery
	}
	root, err := privateInfo(selection.Directory, in.OwnerUID, true)
	if err != nil {
		return nil, err
	}
	raw, err := readPinned(selection.Manifest, in.OwnerUID)
	if err != nil {
		return nil, err
	}
	if err = requireEvidenceFields(raw, "format_version", "mode", "validation_only", "ready_for_adoption", "source_generation_stable", "source", "owner_uid", "base_profile", "base_profile_identity", "base_manifest_sha256", "base_database_sha256", "secret_source_generation", "categories", "captured_file_sha256", "captured_file_modes", "captured_directory_modes"); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, errRecovery
	}
	for _, name := range []string{"schedulers_enabled", "session_adoption_enabled", "resume_enabled", "plugin_execution_enabled", "outbound_connections_enabled", "keychain_access_performed"} {
		if value, exists := fields[name]; exists && !bytes.Equal(bytes.TrimSpace(value), []byte("false")) {
			return nil, errRecovery
		}
	}
	var proof sensitiveOverlayProof
	if decode(raw, &proof) != nil || proof.Version != 2 || proof.Mode != "sensitive-snapshot" || !proof.Validation || proof.Ready || !proof.Stable || proof.OwnerUID != in.OwnerUID || proof.BaseProfile != in.SourceProfile || proof.BaseManifest != in.Manifest.SHA256 || proof.BaseDatabase != source["otto.db"] {
		return nil, errRecovery
	}
	var base struct {
		Source           string          `json:"source"`
		SecretGeneration json.RawMessage `json:"secret_source_generation"`
	}
	if decode(baseRaw, &base) != nil || !filepath.IsAbs(base.Source) || filepath.Clean(base.Source) != base.Source || strings.ContainsRune(base.Source, '\x00') || proof.Source != base.Source || !sameSensitiveJSON(proof.SecretGeneration, base.SecretGeneration) {
		return nil, errRecovery
	}
	categories, err := sensitiveCategories(selection.Categories)
	if err != nil {
		return nil, err
	}
	declared, err := sensitiveCategories(proof.Categories)
	if err != nil || !reflect.DeepEqual(categories, declared) {
		return nil, errRecovery
	}
	all, err := snapshot(ctx, selection.Directory, in.OwnerUID)
	if err != nil {
		return nil, err
	}
	if all["migration-manifest.json"] != selection.Manifest.SHA256 || all["\x00mode:migration-manifest.json"] != "600" || all["\x00mode:"+validationMarker] != "600" {
		return nil, errRecovery
	}
	marker, err := readRegular(filepath.Join(selection.Directory, validationMarker), in.OwnerUID)
	if err != nil || !sensitiveMarker(marker) {
		return nil, errRecovery
	}
	q := &qualifiedSensitiveOverlay{selection: selection, proof: proof, raw: raw, root: root, all: all, payload: map[string]string{}}
	if err = q.baseIdentity(in); err != nil {
		return nil, err
	}
	if proof.Files == nil || proof.Modes == nil || proof.Directories == nil || len(proof.Files) != len(proof.Modes) {
		return nil, errRecovery
	}
	fileCount, dirCount := 0, 0
	for key, hash := range all {
		if strings.HasPrefix(key, "\x00mode:") {
			continue
		}
		if strings.HasPrefix(key, "\x00dir:") {
			relative := strings.TrimPrefix(key, "\x00dir:")
			mode, ok := proof.Directories[relative]
			if !ok || mode != 0700 || hash != strconv.FormatUint(uint64(mode), 8) || !sensitivePayloadPath(relative, true, categories) {
				return nil, errRecovery
			}
			for _, existing := range []map[string]string{source, native} {
				if _, collision := existing[relative]; collision {
					return nil, errRecovery
				}
				if prior, shared := existing[key]; shared && prior != hash {
					return nil, errRecovery
				}
			}
			q.payload[key] = hash
			dirCount++
			continue
		}
		if key == "migration-manifest.json" || key == validationMarker {
			continue
		}
		mode, ok := proof.Modes[key]
		if !ok || (mode != 0600 && mode != 0700) || all["\x00mode:"+key] != strconv.FormatUint(uint64(mode), 8) || !digestPattern.MatchString(hash) || proof.Files[key] != hash || !sensitivePayloadPath(key, false, categories) {
			return nil, errRecovery
		}
		for _, existing := range []map[string]string{source, native} {
			if _, collision := existing[key]; collision {
				return nil, errRecovery
			}
			if _, collision := existing["\x00dir:"+key]; collision {
				return nil, errRecovery
			}
		}
		q.payload[key] = hash
		q.payload["\x00mode:"+key] = all["\x00mode:"+key]
		fileCount++
	}
	if fileCount != len(proof.Files) || dirCount != len(proof.Directories) {
		return nil, errRecovery
	}
	return q, nil
}

func (q *qualifiedSensitiveOverlay) recheck(ctx context.Context, in Inputs) error {
	if q == nil {
		return nil
	}
	if err := canonicalPath(q.selection.Directory); err != nil {
		return err
	}
	info, err := privateInfo(q.selection.Directory, in.OwnerUID, true)
	if err != nil || !os.SameFile(q.root, info) {
		return errRecovery
	}
	if err = q.baseIdentity(in); err != nil {
		return err
	}
	if _, err = readPinned(q.selection.Manifest, in.OwnerUID); err != nil {
		return err
	}
	return verifySnapshot(ctx, q.selection.Directory, q.all, in.OwnerUID)
}

// Every receipt reader and capture owner shares the exact versioned archive
// whitelist. Legacy base-only receipts retain their six original artifacts.
func preparedArchiveNames(version int) ([]string, error) {
	names := []string{"manifest.json", "metadata.json", "credentials.json", "native.json", "envelope.json", "authority.json"}
	switch version {
	case 1, 3:
	case 2, 4:
		names = append(names, "sensitive-overlay.json")
	default:
		return nil, errRecovery
	}
	return names, nil
}
