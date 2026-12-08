package assistant

import (
	"otto/internal/chronotime"
	"strconv"
	"strings"
	"unicode/utf8"
)

type LimitState struct {
	Provider   string  `json:"provider"`
	AccountID  *string `json:"account_id"`
	Limited    bool    `json:"limited"`
	Until      *string `json:"until"`
	Message    string  `json:"message"`
	Source     string  `json:"source"`
	DetectedAt string  `json:"detected_at"`
}
type LimitHit struct {
	Message string
	Until   *chronotime.Time
}

var limitNeedles = []string{"usage limit reached", "claude ai usage limit reached", "you've hit your limit", "you've hit your usage limit", "you have hit your usage limit", "you've reached your usage limit", "5-hour limit reached", "weekly limit reached", "opus limit reached", "usage limit has been reached", "limit will reset at"}

func takeChars(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n])
}
func DetectLimit(text string) *LimitHit {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	for i := len(lines) - 1; i >= max(0, len(lines)-20); i-- {
		clean := strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[i]), "│|>⎿■ "))
		folded := lower(clean)
		for _, needle := range limitNeedles {
			if strings.HasPrefix(folded, needle) {
				hit := &LimitHit{Message: takeChars(clean, 240)}
				if index := strings.LastIndex(clean, "|"); index >= 0 {
					secs, e := strconv.ParseInt(strings.TrimSpace(clean[index+1:]), 10, 64)
					if e == nil && secs >= 1577836800 && secs < 4102444800 {
						value, e := chronotime.FromUnix(secs, 0)
						if e == nil {
							hit.Until = &value
						}
					}
				}
				return hit
			}
		}
	}
	return nil
}
func StateFor(provider string, account *string, hit LimitHit, source string, now chronotime.Time) LimitState {
	out := LimitState{Provider: provider, AccountID: cloneString(account), Limited: true, Message: hit.Message, Source: source, DetectedAt: now.RFC3339()}
	if hit.Until != nil {
		out.Until = stringPointer(hit.Until.RFC3339())
	}
	return out
}
func cloneLimit(s LimitState) LimitState {
	s.AccountID = cloneString(s.AccountID)
	s.Until = cloneString(s.Until)
	return s
}
func ExpireLimits(list []LimitState, now chronotime.Time) []LimitState {
	out := make([]LimitState, len(list))
	for i, state := range list {
		state = cloneLimit(state)
		if state.Until != nil {
			reset, e := chronotime.ParseRFC3339(*state.Until)
			if e == nil && !reset.After(now) {
				state.Limited = false
			}
		}
		out[i] = state
	}
	return out
}
func UpsertSnapshot(list []LimitState, state LimitState, now chronotime.Time) []LimitState {
	out := []LimitState{}
	same := func(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	for _, old := range list {
		if old.Provider != state.Provider || !same(old.AccountID, state.AccountID) {
			out = append(out, old)
		}
	}
	out = append(out, state)
	return ExpireLimits(out, now)
}
func LimitedProviders(list []LimitState, now chronotime.Time) []string {
	out := []string{}
	for _, state := range list {
		if !state.Limited {
			continue
		}
		limited := false
		if state.Until != nil {
			reset, e := chronotime.ParseRFC3339(*state.Until)
			limited = e != nil || reset.After(now)
		} else {
			detected, e := chronotime.ParseRFC3339(state.DetectedAt)
			if e == nil {
				delta := now.Sub(detected)
				limited = delta.NumSeconds() < 5*60*60
			}
		}
		if limited {
			out = append(out, state.Provider)
		}
	}
	return out
}
