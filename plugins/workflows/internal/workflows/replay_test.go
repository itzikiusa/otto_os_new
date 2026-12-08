package workflows

import (
	"encoding/json"
	"math/rand"
	"os"
	"reflect"
	"testing"
)

// These fixtures are projections of the scrubbed Phase-0 workflow goldens.
// The scheduler receives edge decisions just as it does from the Rust driver.
func TestSourceWorkflowGoldensPreserveStepNumbers(t *testing.T) {
	raw, err := os.ReadFile("testdata/scheduler-goldens.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Replays []struct {
			Name     string
			Graph    Graph
			Outcomes map[string]Outcome
			Numbered map[string]uint32
		}
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Replays) != 11 {
		t.Fatalf("expected 11 frozen workflow scenarios, got %d", len(corpus.Replays))
	}
	random := rand.New(rand.NewSource(42))
	for _, replay := range corpus.Replays {
		t.Run(replay.Name, func(t *testing.T) {
			for cap := 1; cap <= 4; cap++ {
				for iteration := 0; iteration < 25; iteration++ {
					s := schedulerFor(t, replay.Graph, Init{}, cap)
					numbers := map[string]uint32{}
					var running []Start
					for !s.Finished() {
						for _, start := range s.Startable() {
							if start.Kind == Run {
								running = append(running, start)
							}
						}
						if len(running) == 0 {
							if s.Finished() {
								break
							}
							t.Fatalf("graph stalled at cap %d with %v", cap, numbers)
						}
						index := random.Intn(len(running))
						done := running[index]
						running = append(running[:index], running[index+1:]...)
						id := replay.Graph.Nodes[done.Index].ID
						if _, exists := numbers[id]; exists {
							t.Fatalf("step %q ran more than once", id)
						}
						numbers[id] = done.Step
						s.Settle(done.Index, replay.Outcomes[id])
					}
					if !reflect.DeepEqual(numbers, replay.Numbered) {
						t.Fatalf("cap %d, replay %d\ngot  %v\nwant %v", cap, iteration, numbers, replay.Numbered)
					}
				}
			}
		})
	}
}
