package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"otto/internal/spa"
	"otto/internal/threadhistory"
)

func selectedSavedThreadTimeline(plugins *spa.FirstPartyPluginUI, tempDir string) threadhistory.TimelinePlanner {
	return func(ctx context.Context, input []byte) (json.RawMessage, error) {
		if len(input) > 1024*1024 {
			return nil, errors.New("saved Thread timeline input exceeds bound")
		}
		packageUI, ok := plugins.ResolveActive("threads")
		if !ok || packageUI.Worker.Path == "" {
			return nil, errors.New("selected Threads worker unavailable")
		}
		worker := packageUI.Worker
		wire, err := json.Marshal(struct {
			Version int             `json:"version"`
			Input   json.RawMessage `json:"input"`
		}{1, input})
		if err != nil {
			return nil, err
		}

		bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		reply, err := callSelectedSavedPlanner(bounded, tempDir, worker, append(wire, '\n'))
		if err != nil {
			return nil, err
		}
		current, ok := plugins.ResolveActive("threads")
		if !ok || current.Worker != worker {
			return nil, errors.New("selected Threads worker changed")
		}
		if !bytes.HasSuffix(reply, []byte("\n")) || bytes.ContainsAny(reply[:len(reply)-1], "\r\n") {
			return nil, errors.New("invalid saved Thread timeline reply")
		}
		envelope, valid := uniqueSavedPlanObject(reply[:len(reply)-1])
		if !valid || len(envelope) != 2 || string(envelope["version"]) != "1" || envelope["output"] == nil {
			return nil, errors.New("selected Threads worker declined timeline planning")
		}
		return envelope["output"], nil
	}
}
