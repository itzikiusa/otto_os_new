package improve

import (
	"strings"
	"unicode"
)

func addSkill(skills *[]string, name string) {
	if name == "" {
		return
	}
	for _, prior := range *skills {
		if prior == name {
			return
		}
	}
	*skills = append(*skills, name)
}
func CollectSkillMentions(text string, skills *[]string) {
	for _, word := range strings.Fields(text) {
		if !strings.HasPrefix(word, "/") && !strings.HasPrefix(word, "$") {
			continue
		}
		name := strings.TrimRightFunc(word[1:], func(r rune) bool {
			return !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r) || r == '-' || r == '_')
		})
		if len(name) > 2 && !strings.Contains(name, "/") {
			addSkill(skills, name)
		}
	}
}

const untrustedOpen = "<<<OTTO_UNTRUSTED_CONTENT>>>"
const untrustedClose = "<<<END_OTTO_UNTRUSTED_CONTENT>>>"

var rolePrefixes = []string{"system:", "assistant:", "user:", "developer:", "tool:", "function:", "human:", "ai:", "<|im_start|>", "<|im_end|>", "<|system|>", "<|assistant|>", "<|user|>", "[system]", "[assistant]", "[user]", "###system", "### system", "###instruction", "### instruction"}

func escapeUntrusted(raw string) string {
	var out strings.Builder
	for _, line := range strings.SplitAfter(raw, "\n") {
		lower := asciiLower(strings.TrimLeftFunc(strings.TrimSuffix(line, "\n"), unicode.IsSpace))
		for _, prefix := range rolePrefixes {
			if strings.HasPrefix(lower, prefix) {
				out.WriteString("(quoted) ")
				break
			}
		}
		out.WriteString(line)
	}
	value := strings.ReplaceAll(out.String(), untrustedOpen, "<otto_untrusted_open>")
	value = strings.ReplaceAll(value, untrustedClose, "<otto_untrusted_close>")
	return strings.ReplaceAll(value, "```", "ʼʼʼ")
}
func fenceUntrusted(raw string) string {
	return untrustedOpen + "\n" + escapeUntrusted(raw) + "\n" + untrustedClose
}
