package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/spa"
	"otto/internal/telemetry"
)

const jenkinsMaxJobs uint64 = 500
const jenkinsWorkerFrame = 16 * 1024 * 1024

type jenkinsTreeQuery struct {
	folder        string
	depth         uint64
	offset, limit uint64
	paged         bool
}

func parseJenkinsTreeQuery(raw string) (jenkinsTreeQuery, error) {
	q := jenkinsTreeQuery{depth: 2, limit: jenkinsMaxJobs}
	badQuery := core.Error{Kind: core.Invalid, Detail: "invalid Jenkins job tree query"}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return q, badQuery
	}
	for key, items := range values {
		switch key {
		case "folder", "depth", "offset", "limit", "paged":
			if len(items) != 1 {
				return q, badQuery
			}
		}
	}
	q.folder = values.Get("folder")
	for _, field := range []struct {
		name string
		bits int
		dest *uint64
	}{{"depth", 8, &q.depth}, {"offset", 64, &q.offset}, {"limit", 64, &q.limit}} {
		if values.Has(field.name) {
			*field.dest, err = strconv.ParseUint(values.Get(field.name), 10, field.bits)
			if err != nil {
				return q, badQuery
			}
		}
	}
	if values.Has("paged") {
		switch values.Get("paged") {
		case "true":
			q.paged = true
		case "false":
		default:
			return q, badQuery
		}
	}
	q.depth, q.limit = min(max(q.depth, 1), 4), min(max(q.limit, 1), jenkinsMaxJobs)
	return q, nil
}

func jenkinsEscapedJobPath(folder string) (string, error) {
	const digits = "0123456789ABCDEF"
	var path strings.Builder
	for segment := range strings.SplitSeq(folder, "/") {
		if segment == "" {
			continue
		}
		if segment == "." || segment == ".." {
			return "", core.Error{Kind: core.Invalid, Detail: "invalid Jenkins job folder"}
		}
		path.WriteString("job/")
		for i := range len(segment) {
			b := segment[i]
			if b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || strings.ContainsRune("-_.~", rune(b)) {
				path.WriteByte(b)
			} else {
				path.WriteByte('%')
				path.WriteByte(digits[b>>4])
				path.WriteByte(digits[b&15])
			}
		}
		path.WriteByte('/')
	}
	return path.String(), nil
}

func (q jenkinsTreeQuery) target(base *url.URL) (*url.URL, error) {
	path, err := jenkinsEscapedJobPath(q.folder)
	if err != nil {
		return nil, err
	}
	target := *base
	const fields = "_class,name,color,lastBuild[number,result,building,timestamp,duration]"
	tree := fields
	for i := uint64(1); i < q.depth; i++ {
		tree = fields + ",jobs[" + tree + "]{0,501}"
	}
	end := q.offset + min(q.limit+1, math.MaxUint64-q.offset)
	target.RawQuery = url.Values{"tree": {"jobs[" + tree + "]{" +
		strconv.FormatUint(q.offset, 10) + "," + strconv.FormatUint(end, 10) + "}"}}.Encode()
	target.RawPath = base.EscapedPath() + path + "api/json"
	target.Path, err = url.PathUnescape(target.RawPath)
	return &target, err
}

func (h *jenkinsReadHost) readJobPage(ctx context.Context, controller jenkinsSavedController, q jenkinsTreeQuery) (jenkinsJobPage, error) {
	var page jenkinsJobPage
	worker, err := h.selectedCIWorker()
	if err != nil {
		return page, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := h.fetchJobTree(ctx, controller, q)
	if err != nil {
		return page, err
	}
	page, err = telemetry.MeasureResult(ctx, "plugin.ci.job_tree_page", func(ctx context.Context) (jenkinsJobPage, error) {
		return h.projectJobPage(ctx, worker, body, q)
	})
	return page, err
}

func (h *jenkinsReadHost) projectJobPage(ctx context.Context, worker spa.VerifiedFirstPartyWorker, body []byte, q jenkinsTreeQuery) (jenkinsJobPage, error) {
	var page jenkinsJobPage
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not decode the Jenkins job tree."}
	if !utf8.Valid(body) || len(body) > jenkinsWorkerFrame {
		return page, failed
	}
	output, err := h.projectJenkinsRead(ctx, worker,
		jenkinsJobRead{"job_tree_page", string(body), q.folder, q.offset, q.limit}, failed)
	if err != nil {
		return page, err
	}
	if json.Unmarshal(output, &page) != nil || !bytes.HasPrefix(bytes.TrimSpace(page.Jobs), []byte("[")) {
		return jenkinsJobPage{}, failed
	}
	return page, nil
}

func (h *jenkinsReadHost) selectedCIWorker() (spa.VerifiedFirstPartyWorker, error) {
	packageUI, ok := h.packages.ResolveActive("ci")
	if !ok || packageUI.Worker.Path == "" {
		return spa.VerifiedFirstPartyWorker{}, core.Error{Kind: core.Upstream, Detail: "The installed CI worker is unavailable."}
	}
	return packageUI.Worker, nil
}

func (h *jenkinsReadHost) projectJenkinsRead(ctx context.Context, worker spa.VerifiedFirstPartyWorker, input any, failed error) (json.RawMessage, error) {
	return h.projectJenkinsWire(ctx, worker, input, '{', failed)
}

func (h *jenkinsReadHost) projectJenkinsWire(ctx context.Context, worker spa.VerifiedFirstPartyWorker, input any, opening byte, failed error) (json.RawMessage, error) {
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame)+1 >= jenkinsWorkerFrame {
		return nil, failed
	}
	return h.runJenkinsProjection(ctx, worker, nil, bytes.NewReader(append(frame, '\n')), opening, failed)
}

func (h *jenkinsReadHost) runJenkinsProjection(ctx context.Context, worker spa.VerifiedFirstPartyWorker, args []string, input io.Reader, opening byte, failed error) (json.RawMessage, error) {
	dir, err := os.MkdirTemp(h.tempDir, "otto-ci-read-")
	if err != nil {
		return nil, failed
	}
	defer os.RemoveAll(dir)
	executable := filepath.Join(dir, "worker")
	if err := copyVerifiedSavedPlanner(worker, executable); err != nil {
		return nil, failed
	}
	if current, ok := h.packages.ResolveActive("ci"); !ok || current.Worker != worker {
		return nil, failed
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir, "TMPDIR=" + dir, "LC_ALL=C"}
	cmd.Stdin = input
	var output jenkinsWorkerReply
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, failed
	}
	if current, ok := h.packages.ResolveActive("ci"); !ok || current.Worker != worker {
		return nil, failed
	}
	raw := output.Bytes()
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || bytes.ContainsAny(raw[:len(raw)-1], "\r\n") {
		return nil, failed
	}
	fields, ok := uniqueSavedPlanObject(raw[:len(raw)-1])
	if !ok || string(fields["version"]) != "1" || fields["error"] != nil ||
		!bytes.HasPrefix(bytes.TrimSpace(fields["output"]), []byte{opening}) {
		return nil, failed
	}
	return fields["output"], nil
}

type jenkinsJobRead struct {
	Operation string `json:"operation"`
	Body      string `json:"body"`
	Parent    string `json:"parent"`
	Offset    uint64 `json:"offset"`
	Limit     uint64 `json:"limit"`
}

type jenkinsWorkerReply struct{ bytes.Buffer }

func (out *jenkinsWorkerReply) Write(p []byte) (int, error) {
	if len(p) > jenkinsWorkerFrame-out.Len() {
		return 0, errors.New("CI worker reply exceeds its bound")
	}
	return out.Buffer.Write(p)
}
