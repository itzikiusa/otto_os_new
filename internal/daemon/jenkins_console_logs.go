package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const (
	jenkinsConsoleLogRoute        = jenkinsControllersRoute + "/:id/log"
	jenkinsStageLogRoute          = jenkinsControllersRoute + "/:id/stage-log"
	jenkinsLogProjectionOperation = "log_text"
	jenkinsLogProjectionArg       = "--project-console-log"
	jenkinsConsoleFirstTail       = 1024 * 1024
	jenkinsStageTailKeep          = 512 * 1024
	jenkinsStageFollowLimit       = 8 * 1024 * 1024
	jenkinsStageLogTimeout        = 10 * time.Second
)

type jenkinsLogQuery struct {
	jobPath string
	number  uint64
	node    string
	start   uint64
}

func readJenkinsLogQuery(raw string, stage bool) (jenkinsLogQuery, string) {
	var q jenkinsLogQuery
	seen := make(map[string]bool, 4)
	for pair := range strings.SplitSeq(raw, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key = decodeJenkinsLogForm(key)
		switch key {
		case "job", "number", "start":
		case "node":
			if !stage {
				continue
			}
		default:
			continue
		}
		if seen[key] {
			return q, "duplicate field `" + key + "`"
		}
		seen[key] = true
		value = decodeJenkinsLogForm(value)
		switch key {
		case "job":
			path, err := jenkinsEscapedJobPath(value)
			if err != nil {
				return q, "invalid Jenkins job path"
			}
			q.jobPath = path
		case "node":
			q.node = value
		case "number", "start":
			n, message := parseJenkinsLogUint(value)
			if message != "" {
				return q, key + ": " + message
			}
			if key == "number" {
				q.number = n
			} else {
				q.start = n
			}
		}
	}
	for _, key := range []string{"job", "number", "node"} {
		if (key != "node" || stage) && !seen[key] {
			return q, "missing field `" + key + "`"
		}
	}
	return q, ""
}

func decodeJenkinsLogForm(raw string) string {
	if decoded, err := url.QueryUnescape(raw); err == nil {
		return rustutf8.Lossy([]byte(decoded))
	}
	// Form decoding leaves an invalid percent escape literal, as Axum does.
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			if value, err := strconv.ParseUint(raw[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(value))
				i += 2
				continue
			}
		}
		if raw[i] == '+' {
			out.WriteByte(' ')
		} else {
			out.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(out.String()))
}

func parseJenkinsLogUint(value string) (uint64, string) {
	if value == "" {
		return 0, "cannot parse integer from empty string"
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 64)
	if errors.Is(err, strconv.ErrRange) {
		return 0, "number too large to fit in target type"
	}
	if err != nil {
		return 0, "invalid digit found in string"
	}
	return n, ""
}

func (q jenkinsLogQuery) buildPath() string {
	return q.jobPath + strconv.FormatUint(q.number, 10) + "/"
}

type jenkinsLogProjection struct {
	Text         string `json:"text"`
	DroppedLines uint64 `json:"dropped_lines"`
	OmittedBytes uint64 `json:"omitted_bytes,omitempty"`
	Truncated    bool   `json:"truncated"`
}

type jenkinsConsoleLogView struct {
	Text         string `json:"text"`
	NextOffset   uint64 `json:"next_offset"`
	More         bool   `json:"more"`
	DroppedLines uint64 `json:"dropped_lines"`
	Truncated    bool   `json:"truncated"`
	OmittedBytes uint64 `json:"omitted_bytes,omitempty"`
}

type jenkinsStageLogView struct {
	Text         string `json:"text"`
	DroppedLines uint64 `json:"dropped_lines"`
	NextOffset   uint64 `json:"next_offset"`
	Truncated    bool   `json:"truncated,omitempty"`
	Incremental  bool   `json:"incremental,omitempty"`
	OmittedBytes uint64 `json:"omitted_bytes,omitempty"`
}

func (h *jenkinsReadHost) consoleLog(c *gin.Context) {
	h.serveJenkinsLog(c, false)
}

func (h *jenkinsReadHost) stageLog(c *gin.Context) {
	h.serveJenkinsLog(c, true)
}

func (h *jenkinsReadHost) serveJenkinsLog(c *gin.Context, stage bool) {
	q, message := readJenkinsLogQuery(c.Request.URL.RawQuery, stage)
	if message != "" {
		httpjson.Text(c.Writer, http.StatusBadRequest, "Failed to deserialize query string: "+message)
		return
	}
	h.serveJenkinsBuildRead(c, []string{jenkinsLogProjectionOperation},
		func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, worker spa.VerifiedFirstPartyWorker) (any, error) {
			if stage {
				return h.readJenkinsStageLog(ctx, remote, auth, worker, q)
			}
			return h.readJenkinsConsoleLog(ctx, remote, auth, worker, q)
		})
}

func (h *jenkinsReadHost) qualifyJenkinsLogProjection(ctx context.Context, worker spa.VerifiedFirstPartyWorker) error {
	line := strings.Repeat("x", 16*1024)
	const marker = " … [truncated 1 bytes]\n"
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker lacks the Jenkins log operation."}
	projected, err := h.projectJenkinsLog(ctx, worker, line+"x\n", failed)
	if err != nil || projected.Text != line+marker || projected.DroppedLines != 0 || projected.OmittedBytes != 1 || !projected.Truncated {
		return failed
	}
	h.builds.mu.Lock()
	defer h.builds.mu.Unlock()
	if h.builds.qualified == nil {
		h.builds.qualified = make(map[string]spa.VerifiedFirstPartyWorker)
	}
	h.builds.qualified[jenkinsLogProjectionOperation] = worker
	return nil
}

func (h *jenkinsReadHost) projectJenkinsLog(ctx context.Context, worker spa.VerifiedFirstPartyWorker, text string, failed error) (jenkinsLogProjection, error) {
	var projected jenkinsLogProjection
	if text == "" {
		return projected, nil
	}
	doc, err := telemetry.MeasureResult(ctx, "plugin.ci.log_text", func(ctx context.Context) (json.RawMessage, error) {
		return h.runJenkinsProjection(ctx, worker, []string{jenkinsLogProjectionArg}, strings.NewReader(text), '{', failed)
	})
	if err != nil {
		return projected, err
	}
	if json.Unmarshal(doc, &projected) != nil || len(projected.Text) > 512*1024 {
		return projected, failed
	}
	return projected, nil
}

func jenkinsLogUintHeader(headers http.Header, name string, fallback uint64) uint64 {
	if value, message := parseJenkinsLogUint(headers.Get(name)); message == "" {
		return value
	}
	return fallback
}

func (remote jenkinsReadTarget) openJenkinsLog(ctx context.Context, method string, target *url.URL,
	auth jenkinsReadCredentials, operation string) (*http.Response, error) {
	reply, err := remote.startRead(ctx, method, target, auth)
	if err != nil {
		return nil, err
	}
	if reply.StatusCode < 200 || reply.StatusCode >= 300 {
		reply.Body.Close()
		return nil, jenkinsReadUpstreamError(reply.StatusCode, operation)
	}
	return reply, nil
}

func (h *jenkinsReadHost) readJenkinsConsoleLog(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsLogQuery) (jenkinsConsoleLogView, error) {
	var view jenkinsConsoleLogView
	target := remote.jobURL(q.buildPath()+"logText/progressiveText", "")
	target.RawQuery = "start=" + strconv.FormatUint(q.start, 10)
	start := q.start
	if start == 0 {
		head, err := remote.openJenkinsLog(ctx, http.MethodHead, target, auth, "console size")
		if err != nil {
			return view, err
		}
		size := jenkinsLogUintHeader(head.Header, "X-Text-Size", 0)
		head.Body.Close()
		if size > jenkinsConsoleFirstTail {
			start = size - jenkinsConsoleFirstTail
			target.RawQuery = "start=" + strconv.FormatUint(start, 10)
		}
	}
	reply, err := remote.openJenkinsLog(ctx, http.MethodGet, target, auth, "console log")
	if err != nil {
		return view, err
	}
	defer reply.Body.Close()
	raw, err := readJenkinsResponseBody(reply.Body, "console log")
	if err != nil {
		return view, err
	}
	view.NextOffset = jenkinsLogUintHeader(reply.Header, "X-Text-Size", start)
	view.More = reply.Header.Get("X-More-Data") == "true"
	text := normalizedJenkinsLog(raw, auth)
	if start > q.start {
		if _, rest, found := strings.Cut(text, "\n"); found {
			text = rest
		}
	}
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not project the Jenkins console log."}
	projected, err := h.projectJenkinsLog(ctx, worker, text, failed)
	view.Text = maskJenkinsLogCredentials(projected.Text, auth)
	view.DroppedLines = projected.DroppedLines
	view.Truncated = projected.Truncated || start > q.start
	view.OmittedBytes = projected.OmittedBytes
	return view, err
}

type jenkinsStageTail struct {
	body        []byte
	offset      uint64
	dropped     uint64
	truncated   bool
	incremental bool
}

func (h *jenkinsReadHost) readJenkinsStageLog(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials,
	worker spa.VerifiedFirstPartyWorker, q jenkinsLogQuery) (jenkinsStageLogView, error) {
	var view jenkinsStageLogView
	target := remote.jobURL(q.buildPath()+"stages/log", "")
	target.RawQuery = "nodeId=" + strings.ReplaceAll(url.QueryEscape(q.node), "+", "%20")
	tail, err := remote.readStageTail(ctx, target, auth, q.start)
	if err != nil {
		return view, err
	}
	if q.start > 0 && !tail.incremental {
		tail, err = remote.readStageTail(ctx, target, auth, 0)
		if err != nil {
			return view, err
		}
	}
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not project the Jenkins stage log."}
	projected, err := h.projectJenkinsLog(ctx, worker, normalizedJenkinsLog(tail.body, auth), failed)
	if err != nil {
		return view, err
	}
	view.Text = maskJenkinsLogCredentials(projected.Text, auth)
	view.NextOffset = tail.offset
	view.DroppedLines = tail.dropped + projected.DroppedLines
	view.Truncated = tail.truncated || projected.Truncated
	view.Incremental = tail.incremental && !projected.Truncated && projected.DroppedLines == 0
	view.OmittedBytes = projected.OmittedBytes
	return view, nil
}

func (remote jenkinsReadTarget) readStageTail(ctx context.Context, target *url.URL, auth jenkinsReadCredentials, skip uint64) (jenkinsStageTail, error) {
	ctx, cancel := context.WithTimeout(ctx, jenkinsStageLogTimeout)
	defer cancel()
	reply, err := remote.openJenkinsLog(ctx, http.MethodGet, target, auth, "stage log")
	if err != nil {
		return jenkinsStageTail{}, err
	}
	defer reply.Body.Close()
	return collectJenkinsStageTail(ctx, reply.Body, skip)
}

func collectJenkinsStageTail(ctx context.Context, reader io.Reader, skip uint64) (jenkinsStageTail, error) {
	var tail jenkinsStageTail
	buf := make([]byte, 32*1024)
	remaining := uint64(math.MaxUint64)
	if skip > 0 {
		remaining = jenkinsStageFollowLimit
	}
	for {
		n, err := reader.Read(buf)
		var discard uint64
		if tail.offset < skip {
			discard = min(uint64(n), skip-tail.offset)
		}
		tail.offset += discard
		raw := buf[int(discard):n]
		consume := min(uint64(len(raw)), remaining)
		tail.offset += consume
		remaining -= consume
		tail.body = append(tail.body, raw[:consume]...)
		if excess := len(tail.body) - jenkinsStageTailKeep; excess > 0 {
			cut := excess
			if next := bytes.IndexByte(tail.body[excess:], '\n'); next >= 0 {
				cut += next + 1
				tail.dropped += uint64(bytes.Count(tail.body[:cut], []byte{'\n'}))
			}
			tail.body = tail.body[:copy(tail.body, tail.body[cut:])]
			tail.truncated = true
		}
		if consume < uint64(len(raw)) {
			tail.truncated = true
			break
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && tail.offset > 0 && tail.offset >= skip {
				tail.truncated = true
				break
			}
			return jenkinsStageTail{}, core.Error{Kind: core.Upstream, Detail: "Couldn't read the Jenkins stage log."}
		}
	}
	tail.incremental = skip > 0 && tail.offset >= skip
	return tail, nil
}

func normalizedJenkinsLog(raw []byte, auth jenkinsReadCredentials) string {
	// Keep raw invalid UTF-8 within the original transport budget. The
	// selected projector performs the predecessor's lossy conversion.
	text := string(raw)
	const opening, closing = "\x1b[8mha:", "\x1b[0m"
	if strings.Contains(text, opening) {
		var plain strings.Builder
		plain.Grow(len(text))
		for {
			before, after, found := strings.Cut(text, opening)
			plain.WriteString(before)
			if !found {
				break
			}
			_, rest, closed := strings.Cut(after, closing)
			if !closed {
				break
			}
			text = rest
		}
		text = plain.String()
	}
	return maskJenkinsLogCredentials(strings.ReplaceAll(text, "\r\n", "\n"), auth)
}

func maskJenkinsLogCredentials(text string, auth jenkinsReadCredentials) string {
	if auth.token == "" || text == "" {
		return text
	}
	basic := base64.StdEncoding.EncodeToString([]byte(auth.username + ":" + auth.token))
	for _, secret := range []string{basic, auth.token} {
		mask := "*"
		if strings.Trim(secret, "*") == "" {
			mask = "-"
		}
		text = strings.ReplaceAll(text, secret, strings.Repeat(mask, min(len(secret), 10)))
	}
	return text
}
