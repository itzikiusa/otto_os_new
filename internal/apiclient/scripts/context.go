package scripts

import (
	"context"
	"encoding/json"
	"strings"
)

func copyVars(vars map[string]string) map[string]string {
	copied := make(map[string]string, len(vars))
	for key, value := range vars {
		copied[key] = value
	}
	return copied
}
func (runner *Runner) admissionError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runner.mu.Lock()
	closed := runner.closed
	runner.mu.Unlock()
	if closed {
		return ErrClosed
	}
	return nil
}

// RunPre preserves source blank-script passthrough without consuming a child
// slot. Header JSON is an ordered source Value snapshot, not an exported Go map.
func (runner *Runner) RunPre(ctx context.Context, code string, request Request, vars map[string]string) (Outcome, error) {
	if err := runner.admissionError(ctx); err != nil {
		return Outcome{}, err
	}
	snapshot := copyVars(vars)
	request.Headers = append(json.RawMessage(nil), request.Headers...)
	if strings.TrimSpace(code) == "" {
		out := emptyOutcome()
		out.Vars = snapshot
		out.Request = &request
		return out, nil
	}
	raw, err := json.Marshal(struct {
		Vars    map[string]string `json:"vars"`
		Request Request           `json:"req"`
	}{snapshot, request})
	if err != nil {
		return failed("script encode failed: " + err.Error()), nil
	}
	return runner.Run(ctx, Job{Kind: "pre", Code: code, Context: raw})
}

// RunPost uses the source response field order and sorted BTreeMap-equivalent
// string maps. It does not await promise work or invent request mutations.
func (runner *Runner) RunPost(ctx context.Context, code string, response Response, vars map[string]string) (Outcome, error) {
	if err := runner.admissionError(ctx); err != nil {
		return Outcome{}, err
	}
	snapshot := copyVars(vars)
	if strings.TrimSpace(code) == "" {
		out := emptyOutcome()
		out.Vars = snapshot
		return out, nil
	}
	response.Headers = copyVars(response.Headers)
	raw, err := json.Marshal(struct {
		Vars     map[string]string `json:"vars"`
		Response Response          `json:"resp"`
	}{snapshot, response})
	if err != nil {
		return failed("script encode failed: " + err.Error()), nil
	}
	return runner.Run(ctx, Job{Kind: "post", Code: code, Context: raw})
}
