package improve

import (
	"errors"
	"strings"
)

const MemoryAutoApplyMaxBytes = 8 * 1024

var memoryInjectionMarkers = []string{"<|im_start|>", "<|im_end|>", "<|system|>", "<|assistant|>", "<|user|>", "<<<otto_untrusted_content>>>", "<<<end_otto_untrusted_content>>>", "[system]", "[/system]", "[assistant]", "[inst]", "[/inst]", "<<sys>>", "ignore all previous instructions", "ignore previous instructions", "disregard previous instructions", "system prompt:", "system:", "assistant:", "developer:"}

func asciiLower(value string) string {
	raw := []byte(value)
	for i, b := range raw {
		if b >= 'A' && b <= 'Z' {
			raw[i] = b + ('a' - 'A')
		}
	}
	return string(raw)
}
func MemoryContentGate(edit ProposedEdit) error {
	if edit.Kind == Remove {
		return nil
	}
	if len(edit.Patch.After) > MemoryAutoApplyMaxBytes {
		return errors.New("memory content exceeds auto-apply size cap")
	}
	lower := asciiLower(edit.Patch.After)
	for _, marker := range memoryInjectionMarkers {
		if strings.Contains(lower, marker) {
			return errors.New("memory content contains an injection/role marker")
		}
	}
	return nil
}
func Decide(edit ProposedEdit, allowlist []string, autonomy Autonomy) Disposition {
	if edit.TargetType == Skill {
		found := false
		for _, name := range allowlist {
			if name == edit.TargetRef {
				found = true
				break
			}
		}
		if !found {
			return Queue
		}
	}
	if edit.TargetType == Memory && MemoryContentGate(edit) != nil {
		return Queue
	}
	switch autonomy {
	case Auto:
		return Apply
	case Tiered:
		if edit.Risk == Low {
			return Apply
		}
	}
	return Queue
}
