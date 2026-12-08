package cadence

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

func TestActualSourceOracle(t *testing.T) {
	input, e := os.Open("testdata/oracle-input.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer input.Close()
	output, e := os.Open("testdata/oracle-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer output.Close()
	in, out := bufio.NewScanner(input), bufio.NewScanner(output)
	rows := 0
	for in.Scan() {
		if !out.Scan() {
			t.Fatal("source output truncated", out.Err())
		}
		var req struct {
			ID, Op, Zone, Expression, OldTZ string
			Spec, NewSpec                   json.RawMessage
			Now                             Instant
			Last, Created, Armed            *Instant
			WasEnabled                      bool
			Enabled                         *bool
			NewTZ                           *string
		}
		// Field names with underscores deliberately follow the fixture protocol.
		var wire struct {
			ID, Op, Zone, Expression string
			Spec                     json.RawMessage
			Now                      Instant
			Last, Created, Armed     *Instant
			NewSpec                  json.RawMessage `json:"new_spec"`
			WasEnabled               bool            `json:"was_enabled"`
			Enabled                  *bool
			OldTZ                    string  `json:"old_tz"`
			NewTZ                    *string `json:"new_tz"`
		}
		if e := json.Unmarshal(in.Bytes(), &wire); e != nil {
			t.Fatal(e)
		}
		req.ID, req.Op, req.Zone, req.Expression, req.Spec, req.Now, req.Last, req.Created, req.Armed = wire.ID, wire.Op, wire.Zone, wire.Expression, wire.Spec, wire.Now, wire.Last, wire.Created, wire.Armed
		req.NewSpec, req.WasEnabled, req.Enabled, req.OldTZ, req.NewTZ = wire.NewSpec, wire.WasEnabled, wire.Enabled, wire.OldTZ, wire.NewTZ
		var source struct {
			Value               json.RawMessage
			Error, HarnessError *string
		}
		var sourceFields map[string]json.RawMessage
		if e := json.Unmarshal(out.Bytes(), &sourceFields); e != nil {
			t.Fatal(e)
		}
		if _, ok := sourceFields["harness_error"]; ok {
			t.Fatalf("unresolved source harness error row%d: %s", rows, out.Bytes())
		}
		if e := json.Unmarshal(out.Bytes(), &source); e != nil {
			t.Fatal(e)
		}
		rows++
		t.Run(req.ID, func(t *testing.T) {
			z := TaskTZ(req.Zone)
			var value any
			var failure error
			switch req.Op {
			case "validate":
				failure = Validate(req.Spec)
				value = true
			case "describe":
				value = Describe(req.Spec, z)
			case "next":
				value = NextRun(req.Spec, req.Now, z)
			case "once":
				value = OnceAt(req.Spec, z)
			case "due":
				value = IsDue(req.Spec, req.Last, req.Now, z)
			case "since":
				value = IsDueSince(req.Spec, req.Last, req.Created, req.Now, z)
			case "effective":
				value = EffectiveCursor(req.Spec, req.Last, req.Armed)
			case "served":
				value = ServedOccurrence(req.Spec, req.Last, req.Created, req.Now, z)
			case "rearms", "rearms_once":
				var next *json.RawMessage
				if req.NewSpec != nil {
					next = &req.NewSpec
				}
				if req.Op == "rearms" {
					value = Rearms(req.WasEnabled, req.Enabled, req.Spec, next, req.OldTZ, req.NewTZ)
				} else {
					value = RearmsOnce(req.Spec, next)
				}
			case "cron", "cron_next":
				var s *Schedule
				s, failure = ParseCron(req.Expression)
				if failure == nil {
					if req.Op == "cron" {
						value = true
					} else {
						value = s.NextAfter(req.Now, z)
					}
				}
			default:
				t.Fatal("unhandled fixture op", req.Op)
			}
			if source.Error != nil {
				if failure == nil || failure.Error() != *source.Error {
					t.Fatalf("source error %q; got %v (request %s)", *source.Error, failure, in.Bytes())
				}
				return
			}
			got, e := json.Marshal(value)
			if e != nil {
				t.Fatal(e)
			}
			if failure != nil || string(got) != string(source.Value) {
				t.Fatalf("source value %s; got %s %v (request %s)", source.Value, got, failure, in.Bytes())
			}
		})
	}
	if e := in.Err(); e != nil {
		t.Fatal(e)
	}
	if out.Scan() {
		t.Fatal("unexpected extra source rows")
	}
	if e := out.Err(); e != nil {
		t.Fatal(e)
	}
	if rows != 587 {
		t.Fatalf("actual source row count %d", rows)
	}
}
