package adoption

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
)

// CredentialEnvironment preserves the source-selected credential policy for
// this opaque, admitted copied generation. It never opens a credential store,
// accesses Keychain, changes process environment, or falls back after failure.
// Archive hashes describe provenance; current target credentials may legitimately
// change after adoption and are deliberately not compared with the old SHA.
func (a *StartupAdmission) CredentialEnvironment(ctx context.Context, profile string, base []string) ([]string, error) {
	if a == nil || ctx == nil {
		return nil, errRecovery
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.validateLocked(ctx, profile); err != nil {
		return nil, err
	}
	p, err := loadPrepared(ctx, a.directory, a.receiptSHA, true)
	if err != nil {
		return nil, err
	}
	raw, err := readRegular(filepath.Join(a.directory, "selection", "credentials.json"), a.uid)
	if err != nil {
		return nil, err
	}
	if digest(raw) != p.receipt.Archive["credentials.json"] {
		return nil, errRecovery
	}
	var proof struct {
		Version    int               `json:"format_version"`
		Generation string            `json:"generation"`
		Mode       string            `json:"normal_credential_mode"`
		Source     string            `json:"source_selected_mode"`
		Selectors  map[string]string `json:"source_selectors"`
	}
	if json.Unmarshal(raw, &proof) != nil || proof.Version != 1 || proof.Generation != a.generation {
		return nil, errRecovery
	}
	mode, allow := "", ""
	switch proof.Mode {
	case "encrypted":
		mode, allow = "encrypted", "0"
	case "plaintext":
		if proof.Source != "file" || len(proof.Selectors) != 2 || proof.Selectors["OTTO_SECRETS"] != "file" || proof.Selectors["OTTO_SECRETS_ALLOW_PLAINTEXT"] != "1" {
			return nil, errRecovery
		}
		mode, allow = "file", "1"
	default:
		return nil, errRecovery
	}
	result := make([]string, 0, len(base)+2)
	for _, entry := range base {
		if strings.HasPrefix(entry, "OTTO_SECRETS=") || strings.HasPrefix(entry, "OTTO_SECRETS_ALLOW_PLAINTEXT=") {
			continue
		}
		result = append(result, entry)
	}
	result = append(result, "OTTO_SECRETS="+mode, "OTTO_SECRETS_ALLOW_PLAINTEXT="+allow)
	return result, nil
}
