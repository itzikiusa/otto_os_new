package catalog

import (
	"encoding/json"
	"errors"
)

type enabledLibraryInput struct {
	Stored           []string `json:"stored"`
	Defaults         []string `json:"defaults"`
	UIKnown          []string `json:"ui_known"`
	UITools          []string `json:"ui_tools"`
	ActivationOnly   []string `json:"activation_only"`
	AuthorizedClaims []string `json:"authorized_claims"`
}

// EnabledLibrary applies the host's saved selection and merges only claims
// already verified and admitted by the host. The host owns all public schemas.
func EnabledLibrary(raw json.RawMessage) ([]string, error) {
	var input enabledLibraryInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Defaults == nil || input.UIKnown == nil || input.UITools == nil ||
		input.ActivationOnly == nil || input.AuthorizedClaims == nil {
		return nil, errors.New("incomplete enabled library input")
	}

	base := input.Stored
	if base == nil {
		base = append(input.Defaults, input.UITools...)
	} else {
		known, selected := names(input.UIKnown), names(base)
		for _, name := range input.UITools {
			if !known[name] && !selected[name] {
				base = append(base, name)
				selected[name] = true
			}
		}
	}

	activationOnly := names(input.ActivationOnly)
	seen := make(map[string]bool, len(base))
	output := make([]string, 0, len(base)+len(input.AuthorizedClaims))
	for _, name := range base {
		if !activationOnly[name] {
			output = append(output, name)
			seen[name] = true
		}
	}
	for _, name := range input.AuthorizedClaims {
		if !seen[name] {
			output = append(output, name)
			seen[name] = true
		}
	}
	return output, nil
}

func names(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, name := range items {
		out[name] = true
	}
	return out
}
