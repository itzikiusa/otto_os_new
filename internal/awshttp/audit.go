package awshttp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/core"
	"regexp"
	"strings"
)

func (h *Handler) audit(r *http.Request, a auth.Context, action, target string, detail any) {
	b, e := json.Marshal(detail)
	if e != nil {
		return
	}
	raw := json.RawMessage(b)
	user := a.EffectiveUser.ID
	if _, e = audit.New(h.o.Store).Insert(r.Context(), audit.NewAuditEntry{UserID: &user, Action: action, Target: &target, Detail: &raw}); e != nil {
		slog.Warn("AWS audit insert failed", "action", action, "error", e)
	}
}

func (h *Handler) auditSQSOutcome(r *http.Request, a auth.Context, action, target string, detail map[string]any, err error) {
	detail["ok"] = err == nil
	if err != nil {
		// Service details can contain untrusted CLI stderr or request text.
		// Persist the shared problem code and keep the full response unchanged.
		_, failure := core.AsProblem(err)
		detail["error"] = failure.Code
	}
	h.audit(r, a, action, target, detail)
}

var (
	sqsAuditURLPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	sqsAuditARN     = regexp.MustCompile(`^arn:[a-z0-9-]+:sqs:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,80}(\.fifo)?$`)
)

// These projections protect the audit sink without changing service inputs.
func sqsAuditQueueURL(raw string) string {
	if aws.ValidateQueueURL(raw) != nil {
		return "[redacted]"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(raw, "#") || !sqsAuditURLPath.MatchString(u.EscapedPath()) {
		return "[redacted]"
	}
	return aws.RedactStderr(raw)
}

func sqsAuditQueueARN(raw string) string {
	if raw == "" {
		return ""
	}
	if len(raw) > 2048 || !sqsAuditARN.MatchString(raw) {
		return "[redacted]"
	}
	return aws.RedactStderr(raw)
}
