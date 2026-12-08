package events

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Snapshot derived from otto-core/src/event.rs, including serde field attributes.
// It is fixture evidence, not a generic implementation of pending variants.
//
//go:embed testdata/source-events.json
var sourceFixtureJSON []byte

var sourceFactories = map[string]func() Event{
	"session_status":                 func() Event { return &SessionStatus{} },
	"session_created":                func() Event { return &SessionCreated{} },
	"session_archive_changed":        func() Event { return &SessionArchiveChanged{} },
	"session_meta_updated":           func() Event { return &SessionMetaUpdated{} },
	"session_renamed":                func() Event { return &SessionRenamed{} },
	"session_removed":                func() Event { return &SessionRemoved{} },
	"session_attention":              func() Event { return &SessionAttention{} },
	"notice":                         func() Event { return &Notice{} },
	"notification":                   func() Event { return &Notification{} },
	"improvement_run_started":        func() Event { return &ImprovementRunStarted{} },
	"improvement_run_finished":       func() Event { return &ImprovementRunFinished{} },
	"improvement_edit_applied":       func() Event { return &ImprovementEditApplied{} },
	"improvement_approval_pending":   func() Event { return &ImprovementApprovalPending{} },
	"trail_appended":                 func() Event { return &TrailAppended{} },
	"tasks_updated":                  func() Event { return &TasksUpdated{} },
	"api_history_appended":           func() Event { return &ApiHistoryAppended{} },
	"api_run_progress":               func() Event { return &ApiRunProgress{} },
	"api_client_changed":             func() Event { return &ApiClientChanged{} },
	"swarm_run_updated":              func() Event { return &SwarmRunUpdated{} },
	"swarm_task_updated":             func() Event { return &SwarmTaskUpdated{} },
	"swarm_project_cleared":          func() Event { return &SwarmProjectCleared{} },
	"swarm_message_posted":           func() Event { return &SwarmMessagePosted{} },
	"swarm_status":                   func() Event { return &SwarmStatus{} },
	"swarm_goal_updated":             func() Event { return &SwarmGoalUpdated{} },
	"usage_metrics_tick":             func() Event { return &UsageMetricsTick{} },
	"product_changed":                func() Event { return &ProductChanged{} },
	"plan_run":                       func() Event { return &PlanRun{} },
	"review_changed":                 func() Event { return &ReviewChanged{} },
	"goal_loop_updated":              func() Event { return &GoalLoopUpdated{} },
	"improvement_updated":            func() Event { return &ImprovementUpdated{} },
	"workflow_run_updated":           func() Event { return &WorkflowRunUpdated{} },
	"skill_eval_updated":             func() Event { return &SkillEvalUpdated{} },
	"skill_review_updated":           func() Event { return &SkillReviewUpdated{} },
	"insight_ready":                  func() Event { return &InsightReady{} },
	"budget_exceeded":                func() Event { return &BudgetExceeded{} },
	"canvas_updated":                 func() Event { return &CanvasUpdated{} },
	"canvas_session_started":         func() Event { return &CanvasSessionStarted{} },
	"mockup_updated":                 func() Event { return &MockupUpdated{} },
	"design_artifact_updated":        func() Event { return &DesignArtifactUpdated{} },
	"design_link_updated":            func() Event { return &DesignLinkUpdated{} },
	"design_learning_update":         func() Event { return &DesignLearningUpdate{} },
	"design_assist_updated":          func() Event { return &DesignAssistUpdated{} },
	"design_variants_ready":          func() Event { return &DesignVariantsReady{} },
	"mockup_session_started":         func() Event { return &MockupSessionStarted{} },
	"db_assist_session_started":      func() Event { return &DbAssistSessionStarted{} },
	"db_assist_updated":              func() Event { return &DbAssistUpdated{} },
	"work_graph_updated":             func() Event { return &WorkGraphUpdated{} },
	"finding_updated":                func() Event { return &FindingUpdated{} },
	"finding_action_started":         func() Event { return &FindingActionStarted{} },
	"proof_pack_exported":            func() Event { return &ProofPackExported{} },
	"proof_pack_updated":             func() Event { return &ProofPackUpdated{} },
	"scheduled_task_run_updated":     func() Event { return &ScheduledTaskRunUpdated{} },
	"personal_agent_run_updated":     func() Event { return &PersonalAgentRunUpdated{} },
	"personal_agent_activity":        func() Event { return &PersonalAgentActivity{} },
	"agent_room_message":             func() Event { return &AgentRoomMessage{} },
	"otto_run_updated":               func() Event { return &OttoRunUpdated{} },
	"canvas_refs_changed":            func() Event { return &CanvasRefsChanged{} },
	"repo_status_changed":            func() Event { return &RepoStatusChanged{} },
	"browser_tab_updated":            func() Event { return &BrowserTabUpdated{} },
	"browser_annotation_added":       func() Event { return &BrowserAnnotationAdded{} },
	"browser_live_session_updated":   func() Event { return &BrowserLiveSessionUpdated{} },
	"browser_engine_install_updated": func() Event { return &BrowserEngineInstallUpdated{} },
	"aws_account_updated":            func() Event { return &AwsAccountUpdated{} },
	"aws_install_updated":            func() Event { return &AwsInstallUpdated{} },
	"k8s_cluster_updated":            func() Event { return &K8sClusterUpdated{} },
	"k8s_install_updated":            func() Event { return &K8sInstallUpdated{} },
	"transcript_appended":            func() Event { return &TranscriptAppended{} },
	"transcript_live":                func() Event { return &TranscriptLive{} },
	"artifact_added":                 func() Event { return &ArtifactAdded{} },
	"history_index_progress":         func() Event { return &HistoryIndexProgress{} },
	"k8s_monitor_cycle":              func() Event { return &K8sMonitorCycle{} },
	"assistant_turn":                 func() Event { return &AssistantTurn{} },
	"assistant_task_update":          func() Event { return &AssistantTaskUpdate{} },
	"assistant_needs_you":            func() Event { return &AssistantNeedsYou{} },
	"assistant_limit":                func() Event { return &AssistantLimit{} },
	"ui_control_requested":           func() Event { return &UiControlRequested{} },
	"mcp_approval_changed":           func() Event { return &McpApprovalChanged{} },
	"resource_access_changed":        func() Event { return &ResourceAccessChanged{} },
	"notifications_changed":          func() Event { return &NotificationsChanged{} },
	"workbench_doc_changed":          func() Event { return &WorkbenchDocChanged{} },
}

type sourceVariantFixture struct {
	Variant string `json:"variant"`
	Tag     string `json:"tag"`
	Fields  []struct {
		Name     string `json:"name"`
		RustType string `json:"rust_type"`
		OmitNone bool   `json:"omit_none"`
		Default  bool   `json:"default"`
	} `json:"fields"`
	Fixtures []json.RawMessage `json:"fixtures"`
}

func sourceFixtures(t *testing.T) []sourceVariantFixture {
	t.Helper()
	var fixtures []sourceVariantFixture
	if err := json.Unmarshal(sourceFixtureJSON, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 80 || len(sourceFactories) != 80 {
		t.Fatal("source enum inventory incomplete")
	}
	return fixtures
}

func semanticJSON(t *testing.T, raw []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAllSourceVariantsRoundTripAndNumericWidths(t *testing.T) {
	for _, fixture := range sourceFixtures(t) {
		t.Run(fixture.Variant, func(t *testing.T) {
			factory := sourceFactories[fixture.Tag]
			if factory == nil {
				t.Fatal("missing concrete event type")
			}
			for _, wire := range fixture.Fixtures {
				event := factory()
				if err := json.Unmarshal(wire, event); err != nil {
					t.Fatal(err)
				}
				if event.TypeName() != fixture.Tag {
					t.Fatalf("type name %s != %s", event.TypeName(), fixture.Tag)
				}
				wantStream := fixture.Tag == "transcript_live" || fixture.Tag == "transcript_appended"
				if event.IsStreaming() != wantStream {
					t.Fatal("streaming classification changed")
				}
				text, err := NewFrame(event).Text()
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(semanticJSON(t, []byte(text)), semanticJSON(t, wire)) {
					t.Fatalf("wire shape mismatch:\ngot %s\nwant %s", text, wire)
				}
				decoded, err := DecodeEvent(wire)
				if err != nil {
					t.Fatal(err)
				}
				if reflect.TypeOf(decoded) != reflect.TypeOf(event) {
					t.Fatalf("decoded concrete type %T, want %T", decoded, event)
				}
				cloned := event.Clone()
				mutateOwnedFields(reflect.ValueOf(event))
				cloneText, err := NewFrame(cloned).Text()
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(semanticJSON(t, []byte(cloneText)), semanticJSON(t, wire)) {
					t.Fatal("Clone aliases mutable producer state")
				}
			}
			typ := reflect.TypeOf(factory()).Elem()
			for _, field := range fixture.Fields {
				rustType := strings.TrimSuffix(strings.TrimPrefix(field.RustType, "Option<"), ">")
				want, number := map[string]reflect.Kind{"i64": reflect.Int64, "u64": reflect.Uint64, "usize": reflect.Uint64, "u32": reflect.Uint32, "u8": reflect.Uint8, "f64": reflect.Float64}[rustType]
				if !number {
					continue
				}
				var got reflect.Type
				for i := 0; i < typ.NumField(); i++ {
					f := typ.Field(i)
					if strings.Split(f.Tag.Get("json"), ",")[0] == field.Name {
						got = f.Type
						break
					}
				}
				if got == nil {
					t.Fatalf("numeric field %s absent", field.Name)
				}
				if got.Kind() == reflect.Pointer {
					got = got.Elem()
				}
				if got.Kind() != want {
					t.Fatalf("%s %s uses %s instead of %s", fixture.Tag, field.Name, got.Kind(), want)
				}
			}
		})
	}
}

func mutateOwnedFields(value reflect.Value) {
	if !value.IsValid() {
		return
	}
	switch value.Kind() {
	case reflect.Interface:
		if !value.IsNil() {
			mutateOwnedFields(value.Elem())
		}
	case reflect.Pointer:
		if !value.IsNil() {
			mutateOwnedFields(value.Elem())
		}
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			if value.Field(i).CanSet() {
				mutateOwnedFields(value.Field(i))
			}
		}
	case reflect.Slice:
		for i := 0; i < value.Len(); i++ {
			mutateOwnedFields(value.Index(i))
		}
	case reflect.String:
		if value.CanSet() {
			value.SetString("mutated")
		}
	case reflect.Bool:
		if value.CanSet() {
			value.SetBool(!value.Bool())
		}
	case reflect.Uint8, reflect.Uint32, reflect.Uint64:
		if value.CanSet() {
			value.SetUint(0)
		}
	case reflect.Int64:
		if value.CanSet() {
			value.SetInt(0)
		}
	case reflect.Float64:
		if value.CanSet() {
			value.SetFloat(0)
		}
	}
}

func TestDecodeRejectsUnknownTagsAndMissingRequiredFields(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{"type":"unknown"}`, `{"type":"usage_metrics_tick"}`, `{"type":"usage_metrics_tick","ts":null}`, `{"type":"plan_run","workspace_id":"w","story_id":"s","session_ids":null,"interactive":false}`} {
		if _, err := DecodeEvent([]byte(raw)); err == nil {
			t.Fatalf("invalid source event accepted: %s", raw)
		}
	}
}

func TestSourceSerdeDefaultsAndOptionalOmissions(t *testing.T) {
	raw := []byte(`{"type":"workflow_run_updated","workspace_id":"w","run_id":"r","status":"success"}`)
	event, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	text, err := NewFrame(event).Text()
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"type":"workflow_run_updated","workspace_id":"w","run_id":"r","status":"success","node_id":null,"rev":0,"nodes_done":0,"nodes_total":0,"waiting_approval":false}`)
	if !reflect.DeepEqual(semanticJSON(t, []byte(text)), semanticJSON(t, want)) {
		t.Fatalf("defaults: %s", text)
	}
	for _, raw := range []string{`{"type":"mcp_approval_changed","status":"expired"}`, `{"type":"resource_access_changed"}`, `{"type":"repo_status_changed","workspace_id":"w","repo_id":"r","paths":[]}`} {
		event, err := DecodeEvent([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		text, err := NewFrame(event).Text()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(semanticJSON(t, []byte(text)), semanticJSON(t, []byte(raw))) {
			t.Fatalf("optional shape: %s", text)
		}
	}
}
