package mongodb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const scriptTailBytes = 16 * 1024
const scriptMaxCellBytes = 1048576

type scriptOutput struct {
	lines            []string
	current          []byte
	currentClipped   bool
	maxLines, budget int
	truncated        bool
	tail             []byte
}

func newScriptOutput(lines, bytes int) *scriptOutput {
	return &scriptOutput{maxLines: lines, budget: bytes}
}
func (o *scriptOutput) push(chunk []byte) {
	o.tail = append(o.tail, chunk...)
	if len(o.tail) > 2*scriptTailBytes {
		o.tail = append([]byte(nil), o.tail[len(o.tail)-scriptTailBytes:]...)
	}
	for {
		pos := strings.IndexByte(string(chunk), '\n')
		if pos < 0 {
			o.append(chunk)
			return
		}
		o.append(chunk[:pos])
		o.endLine()
		chunk = chunk[pos+1:]
	}
}
func (o *scriptOutput) append(data []byte) {
	if len(data) == 0 {
		return
	}
	if len(o.lines) >= o.maxLines || o.budget == 0 {
		o.truncated = true
		return
	}
	lineRoom := max(0, scriptMaxCellBytes-len(o.current))
	room := min(lineRoom, o.budget)
	take := min(len(data), room)
	o.current = append(o.current, data[:take]...)
	o.budget -= take
	if take < len(data) {
		if take == lineRoom {
			o.currentClipped = true
		} else {
			o.truncated = true
		}
	}
}
func (o *scriptOutput) endLine() {
	if len(o.lines) >= o.maxLines || o.budget == 0 && len(o.current) == 0 {
		o.truncated = true
		o.current = nil
		return
	}
	line := strings.ToValidUTF8(string(o.current), "�")
	line = strings.TrimSuffix(line, "\r")
	if o.currentClipped {
		line += "…[line truncated]"
		o.currentClipped = false
	}
	o.lines = append(o.lines, line)
	o.current = nil
}
func (o *scriptOutput) finish() ([]string, bool, string) {
	if len(o.current) > 0 || o.currentClipped {
		o.endLine()
	}
	return o.lines, o.truncated, strings.ToValidUTF8(string(o.tail), "�")
}
func drainScript(reader io.Reader, out *scriptOutput) error {
	chunk := make([]byte, 64*1024)
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			out.push(chunk[:n])
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
func jsString(value string) string { data, _ := json.Marshal(value); return string(data) }
func mongoshPrelude(uri, database string) string {
	prelude := "db = connect(" + jsString(uri) + ");\n"
	if database = strings.TrimSpace(database); database != "" {
		prelude += "db = db.getSiblingDB(" + jsString(database) + ");\n"
	}
	return prelude
}
func mongoshExpression(statement string, maxRows uint64) string {
	return fmt.Sprintf(`(async () => {
const value = await (
%s
);
const emit = item => print(EJSON.stringify(item, {relaxed: false}));
if (value && typeof value.hasNext === 'function' && typeof value.next === 'function') {
  try {
    for (let n = 0; n <= %d && await value.hasNext(); n++) emit(await value.next());
  } finally { if (typeof value.close === 'function') await value.close(); }
} else if (Array.isArray(value)) {
  for (const item of value.slice(0, %d + 1)) emit(item);
} else if (value !== undefined) { emit(value); }
})();
`, statement, maxRows, maxRows)
}
func humanDuration(d time.Duration) string {
	seconds := int64(d / time.Second)
	switch {
	case seconds == 0:
		return fmt.Sprintf("%dms", d/time.Millisecond)
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds%60 == 0:
		return fmt.Sprintf("%d minutes", seconds/60)
	default:
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
}

type scriptResult struct {
	Lines     []string
	Truncated bool
}

// command is a host-owned injection seam for a private test subprocess. No
// caller-supplied query/config field can select an executable or argv prefix.
type mongoshRunner struct {
	command func(context.Context, ...string) *exec.Cmd
}

func (runner mongoshRunner) run(parent context.Context, uri, database, body string, expression bool, maxRows uint64, timeout time.Duration) (scriptResult, error) {
	var result scriptResult
	file, err := os.CreateTemp("", "otto-mongosh-*.js")
	if err != nil {
		return result, fmt.Errorf("script temp file: %w", err)
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0600); err != nil {
		file.Close()
		return result, fmt.Errorf("script temp file: %w", err)
	}
	if expression {
		body = mongoshExpression(body, maxRows)
	}
	_, err = io.WriteString(file, mongoshPrelude(uri, database)+body)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return result, fmt.Errorf("script temp file: %w", err)
	}
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	args := []string{"--nodb", "--quiet", "--file", file.Name()}
	var cmd *exec.Cmd
	if runner.command != nil {
		cmd = runner.command(ctx, args...)
	} else {
		cmd = exec.CommandContext(ctx, "mongosh", args...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// This operation retains the original child until its sole Wait. Disable
	// os/exec's context watcher: a custom group Cancel could otherwise run
	// concurrently with Wait after the original leader has been reaped.
	cmd.Cancel = nil
	cmd.WaitDelay = 0
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return result, fmt.Errorf("mongosh: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return result, fmt.Errorf("mongosh: %w", err)
	}
	if err = cmd.Start(); err != nil {
		if os.IsNotExist(err) {
			return result, fmt.Errorf("this input requires mongosh (a script or a shell expression beyond the native parser), but `mongosh` was not found on the daemon's PATH. Install it (`brew install mongosh`) and ensure it is available on the daemon's PATH before retrying.")
		}
		return result, fmt.Errorf("spawn mongosh: %w", err)
	}
	lines := 10000
	if expression {
		lines = int(min(maxRows, uint64(^uint(0)>>1)))
	}
	out := newScriptOutput(lines, 16*1024*1024)
	errout := newScriptOutput(0, 0)
	var wg sync.WaitGroup
	var readOutErr, readErrErr error
	wg.Add(2)
	go func() { defer wg.Done(); readOutErr = drainScript(stdout, out) }()
	go func() { defer wg.Done(); readErrErr = drainScript(stderr, errout) }()
	notification, owner := newMongoshOwnership(cmd, wg.Wait)
	waitErr := mongoshWaitOwned(ctx, notification, owner)
	if ctx.Err() != nil {
		if parent.Err() != nil {
			return result, parent.Err()
		}
		return result, fmt.Errorf("mongosh script timed out after %s", humanDuration(timeout))
	}
	if readOutErr != nil {
		return result, fmt.Errorf("mongosh: %w", readOutErr)
	}
	if readErrErr != nil {
		return result, fmt.Errorf("mongosh: %w", readErrErr)
	}
	kept, truncated, stdoutTail := out.finish()
	_, _, stderrTail := errout.finish()
	if waitErr != nil {
		code := "killed by signal"
		if cmd.ProcessState.ExitCode() >= 0 {
			code = fmt.Sprint(cmd.ProcessState.ExitCode())
		}
		clip := func(s string) string {
			r := []rune(strings.TrimSpace(s))
			if len(r) > 4000 {
				r = r[len(r)-4000:]
			}
			return string(r)
		}
		return result, fmt.Errorf("mongosh exited %s\n%s\n%s", code, clip(stderrTail), clip(stdoutTail))
	}
	return scriptResult{kept, truncated}, nil
}
