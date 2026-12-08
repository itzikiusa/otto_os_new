package issues

import (
	"encoding/json"
	"fmt"
	"otto/internal/rustdebug"
	"strconv"
)

type PageExpect struct {
	Title              string
	SpaceKey, ParentID *string
	Version            int64
	Storage            string
}

func issueValueAt(v any, path ...string) any {
	for _, p := range path {
		var ok bool
		v, ok = issueObjectGet(v, p)
		if !ok {
			return nil
		}
	}
	return v
}

func issueStringAt(v any, path ...string) string { s, _ := issueValueAt(v, path...).(string); return s }
func issueInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, e := strconv.ParseInt(string(n), 10, 64)
		return i, e == nil
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint:
		if uint64(n) <= 9223372036854775807 {
			return int64(n), true
		}
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		if n <= 9223372036854775807 {
			return int64(n), true
		}
	}
	return 0, false
}
func issueValueString(v any) string {
	if v == nil {
		return "(none)"
	}
	if s, ok := v.(string); ok {
		return s
	}
	return issueCompactValue(v)
}
func bodyChecks(sent string, body any, out []VerificationCheck) []VerificationCheck {
	stored := issueStringAt(body, "body", "storage", "value")
	out = append(out, outlineCheck("body_structure", StorageOutline(sent), StorageOutline(stored)))
	return append(out, textCheck("body_text", StoragePlainText(sent), StoragePlainText(stored)))
}
func comparePage(exp PageExpect, body any) []VerificationCheck {
	title := issueValueString(issueValueAt(body, "title"))
	out := []VerificationCheck{verificationCheck("title", title == exp.Title, "expected "+rustdebug.Quote(exp.Title)+", got "+rustdebug.Quote(title))}
	if exp.SpaceKey != nil {
		got := issueValueString(issueValueAt(body, "space", "key"))
		out = append(out, verificationCheck("space", asciiLower(got) == asciiLower(*exp.SpaceKey), fmt.Sprintf("expected %s, got %s", *exp.SpaceKey, got)))
	}
	if exp.ParentID != nil {
		got := "(none)"
		a, _ := issueValueAt(body, "ancestors").([]any)
		if len(a) > 0 {
			got = issueValueString(issueValueAt(a[len(a)-1], "id"))
		}
		out = append(out, verificationCheck("parent", got == *exp.ParentID, fmt.Sprintf("expected %s, got %s", *exp.ParentID, got)))
	}
	version, ok := issueInt64(issueValueAt(body, "version", "number"))
	got := "(none)"
	if ok {
		got = strconv.FormatInt(version, 10)
	}
	out = append(out, verificationCheck("version", ok && version == exp.Version, fmt.Sprintf("expected %d, got %s", exp.Version, got)))
	return bodyChecks(exp.Storage, body, out)
}
func compareComment(pageID, storage string, body any) []VerificationCheck {
	container := issueValueString(issueValueAt(body, "container", "id"))
	return bodyChecks(storage, body, []VerificationCheck{verificationCheck("container", container == pageID, "expected page "+pageID+", got "+container)})
}
