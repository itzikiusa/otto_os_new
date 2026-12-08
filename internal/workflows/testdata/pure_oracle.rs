// Pure source oracle: serde/json only; no daemon, processes, providers or state.
use serde::{Serialize,Deserialize};
use serde_json::{Value,json};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct RetryPolicy {
    /// Extra attempts after the first (0 = run once). Clamped to 5 by the engine.
    #[serde(default)]
    pub max_attempts: u32,
    /// Initial backoff before the first retry, in milliseconds. Clamped to 60000.
    #[serde(default)]
    pub backoff_ms: u64,
    /// Multiplier applied to the backoff after each retry (default 2.0).
    #[serde(default = "default_retry_factor")]
    pub factor: f64,
}

fn default_retry_factor() -> f64 {
    2.0
}

impl Default for RetryPolicy {
    fn default() -> Self {
        Self {
            max_attempts: 0,
            backoff_ms: 0,
            factor: 2.0,
        }
    }
}

impl RetryPolicy {
    /// Clamp to sane bounds before the engine uses it.
    pub fn clamped(&self) -> RetryPolicy {
        RetryPolicy {
            max_attempts: self.max_attempts.min(5),
            backoff_ms: self.backoff_ms.min(60_000),
            factor: if self.factor.is_finite() && self.factor >= 1.0 {
                self.factor.min(10.0)
            } else {
                2.0
            },
        }
    }
}

/// A node in a workflow graph. `kind` selects the executor behavior (see the
/// node-type catalog in `otto-server`); `params` is the node's configuration.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WorkflowNode {
    pub id: String,
    pub kind: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub x: f64,
    #[serde(default)]
    pub y: f64,
    #[serde(default)]
    pub params: Value,
    /// Optional retry policy for this node (migration-free; stored in graph_json).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub retry: Option<RetryPolicy>,
}

/// A directed connection from one node's output to another node's input.
///
/// `condition` is an optional [`crate::expr`] expression evaluated against
/// `{ output, input, node, run }` after the source node succeeds; the edge is
/// "active" (propagates output / makes its target runnable) only when the
/// expression is truthy. An absent condition is always active — the legacy
/// behavior, so existing graphs are unchanged. Stored in graph_json.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WorkflowEdge {
    pub id: String,
    pub source: String,
    pub target: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub condition: Option<String>,
}

/// The full node graph.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WorkflowGraph {
    #[serde(default)]
    pub nodes: Vec<WorkflowNode>,
    #[serde(default)]
    pub edges: Vec<WorkflowEdge>,
}



#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NodeTypeSpec {
    pub kind: String,
    pub label: String,
    pub category: String,
    pub description: String,
    /// Number of input ports (0 = trigger/source node).
    pub inputs: u8,
    /// Number of output ports.
    pub outputs: u8,
    /// Accent color (hex) for the node card.
    pub color: String,
    /// Icon name (matches the UI Icon set).
    pub icon: String,
    /// JSON-Schema-ish description of this kind's output shape (the keys it
    /// produces). Drives the UI's expression hints and the engine's warn-only
    /// output validation. `None` when the output is free-form.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub output_schema: Option<Value>,
    /// JSON-Schema-ish description of this kind's params (best-effort; for the UI).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub params_schema: Option<Value>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WorkflowTemplate {
    pub id: String,
    pub name: String,
    pub description: String,
    pub instructions: String,
    /// Icon name for the UI.
    pub icon: String,
    pub graph: WorkflowGraph,
}

pub fn node_catalog() -> Vec<NodeTypeSpec> {
    let n = |kind: &str,
             label: &str,
             category: &str,
             description: &str,
             inputs: u8,
             outputs: u8,
             color: &str,
             icon: &str| NodeTypeSpec {
        kind: kind.to_string(),
        label: label.to_string(),
        category: category.to_string(),
        description: description.to_string(),
        inputs,
        outputs,
        color: color.to_string(),
        icon: icon.to_string(),
        output_schema: output_schema_for(kind),
        params_schema: None,
    };
    let mut specs = vec![
        n("manual_trigger", "Manual Trigger", "Triggers",
          "Starts the workflow and emits its input payload.", 0, 1, "#6b7bff", "play"),
        n("agent_prompt", "Agent", "AI",
          "Run an agent turn with a prompt (params: provider, skill/skills to inject, cwd); outputs its reply.", 1, 1, "#d97cff", "command"),
        n("prepare_context", "Prepare relevant data", "AI",
          "App-side context gathering: fetches a referenced Jira ticket (params: key/account_id/require) into jira-<KEY>.md, then optionally runs an analysis agent (params: prompt/provider).", 1, 1, "#d97cff", "download"),
        n("http_request", "HTTP Request", "Network",
          "Call an HTTP endpoint and capture the response.", 1, 1, "#46c0a0", "globe"),
        n("transform", "Set / Transform", "Data",
          "Merge static JSON into the data flowing through.", 1, 1, "#9aa0aa", "edit"),
        n("delay", "Delay", "Flow",
          "Wait a number of milliseconds, then continue.", 1, 1, "#9aa0aa", "clock"),
        n("log", "Log", "Flow",
          "Record the incoming data in the run log; pass it through.", 1, 1, "#9aa0aa", "note"),
        n("game_engine", "Game Engine", "Game",
          "Assemble a slot game from approved assets (RNG, paytable, reels).", 1, 1, "#57b9ff", "box"),
        n("verifier", "Verifier", "Game",
          "Verify the built game (RNG fairness, RTP, asset integrity).", 1, 1, "#57d98b", "check"),
        // --- Module-native nodes (wired into in-process services) -----------
        n("db_query", "DB Query", "Data",
          "Run a read-only SQL query against a saved DB-Explorer connection.", 1, 1, "#5aafdf", "database"),
        n("broker_peek", "Broker Peek", "Data",
          "Consume up to N recent messages from a Kafka topic.", 1, 1, "#f0a040", "list"),
        n("channel_notify", "Channel Notify", "Integrations",
          "Send a message to a configured Slack/Telegram integration.", 1, 1, "#46c56a", "message-square"),
        n("budget_gate", "Budget Gate", "Flow",
          "Check spend caps: continue if under budget, stop (error) if blocked.", 1, 1, "#e04c4c", "shield"),
        n("human_approval", "Human Approval", "Flow",
          "Pause the run until an operator calls the resume endpoint.", 1, 1, "#f0c040", "user-check"),
        n("condition", "Condition", "Flow",
          "Evaluate an expression on the input; outputs { result, value }. Pair with edge conditions to branch.", 1, 1, "#f0c040", "git-branch"),
        n("loop", "Repeat (Until)", "Flow",
          "Re-run inner steps until an expression holds or max iterations (e.g. fix → review until score ≥ 80).", 1, 1, "#f0c040", "repeat"),
        // Swarm task: wired — enqueues via SwarmRepo. Requires swarm_id +
        // project_id in params; the task is created in "todo" status so the
        // swarm coordinator picks it up on its next tick.
        n("swarm_task", "Swarm Task", "AI",
          "Enqueue a task in a running Agent Swarm project.", 1, 1, "#a070ff", "users"),
        // --- Product nodes (wired: run a real single-agent turn over the story's
        // context + the matching product skill, as a visible session). ---------
        n("product_analyze", "Product Analyze", "Product",
          "Analyze a product story (grill lens) over its real context; outputs the analysis.", 1, 1, "#ff8c42", "file-text"),
        n("product_rewrite", "Product Rewrite", "Product",
          "Rewrite a product story (jira-story-writer); optionally save a new version.", 1, 1, "#ff8c42", "edit"),
        n("product_plan", "Product Plan", "Product",
          "Break a story into an implementation plan (story-task-breakdown); optional version.", 1, 1, "#ff8c42", "map"),
        n("product_publish", "Product Publish", "Product",
          "Publish a story as a Confluence RFC or a Jira issue (dry-run by default).", 1, 1, "#ff8c42", "upload"),
        n("canvas", "Canvas Diagram", "Product",
          "Generate/update a Canvas scene (mermaid/excalidraw) from a prompt via an agent.", 1, 1, "#57b9ff", "image"),
        // review_run: wired to the local-review engine (run_review_for_branch).
        n("review_run", "Review Run", "AI",
          "Multi-agent code review (params: providers[], lenses[]/skills[], threshold, require_pass) — fans out like PR review, summarizer scores; outputs findings + a 0–100 score + passed.", 1, 1, "#c080ff", "search"),
        n("git_pr", "Git PR", "Network",
          "Draft a PR; with open=true (gate the incoming edge on the review passing) opens it on the remote.", 1, 1, "#46c0a0", "git-pull-request"),
        // api_run: executes an HTTP request via the api-client engine so
        // environment variable substitution and auth apply.  Wired.
        n("api_run", "API Run", "Network",
          "Execute an API-client request with env-var substitution.", 1, 1, "#46c0a0", "send"),
        // self_improve: runs the self-improvement engine in OFFER-ONLY mode
        // (Autonomy::Propose → every edit is queued for approval, never applied)
        // and posts the offered improvements to the trigger's chat thread.
        n("self_improve", "Self-Improve (offer)", "AI",
          "Reflect on recent sessions and OFFER skill/memory improvements (never auto-applied — queued for approval). Posts the offered list to the chat thread.", 1, 1, "#d97cff", "zap"),
    ];
    // `review_run` is the one kind with a declared PARAM schema today: the
    // inspector renders the execution-mode picker from it (R2). Assigned after
    // the fact so the shared `n(…)` closure stays untouched.
    if let Some(spec) = specs.iter_mut().find(|s| s.kind == "review_run") {
        spec.params_schema = Some(json!({
            "type": "object",
            "properties": {
                "allow_summary_fallback": {
                    "type": "boolean", "default": false,
                    "description": "Allow a deterministic summary when reviewer coverage is complete"
                },
                "mode": {
                    "type": "string",
                    "enum": ["fan_out", "orchestrator"],
                    "description": "Execution mode; absent = follow the run override / stored config / fan_out"
                }
            }
        }));
    }
    specs
}

pub fn output_schema_for(kind: &str) -> Option<Value> {
    let obj = |pairs: &[(&str, &str)]| {
        let mut m = serde_json::Map::new();
        for (k, t) in pairs {
            m.insert((*k).to_string(), json!(t));
        }
        Some(json!({ "type": "object", "fields": Value::Object(m) }))
    };
    match kind {
        "agent_prompt" => obj(&[("reply", "string"), ("working_directory", "string")]),
        "prepare_context" => obj(&[("jira", "object")]),
        "http_request" => obj(&[("status", "number"), ("body", "any")]),
        "api_run" => obj(&[
            ("status", "number"),
            ("body", "any"),
            ("truncated", "boolean"),
            ("too_large", "boolean"),
        ]),
        "db_query" => obj(&[
            ("columns", "array"),
            ("rows", "array"),
            ("rows_returned", "number"),
        ]),
        "broker_peek" => obj(&[
            ("topic", "string"),
            ("messages", "array"),
            ("count", "number"),
        ]),
        "budget_gate" => obj(&[("exceeded", "boolean"), ("blocked", "boolean")]),
        "human_approval" => obj(&[("approved", "boolean"), ("approved_by", "string")]),
        "condition" => obj(&[("result", "boolean"), ("value", "any")]),
        "loop" => obj(&[
            ("iterations", "number"),
            ("satisfied", "boolean"),
            ("last", "any"),
        ]),
        "review_run" => obj(&[
            ("review_id", "string"),
            ("status", "string"),
            ("repo_id", "string"),
            ("base", "string"),
            ("worktree", "string"),
            ("blocking", "number"),
            ("advisory", "number"),
            ("checks_requested", "array"),
            ("score", "number"),
            ("threshold", "number"),
            ("passed", "boolean"),
        ]),
        "product_analyze" => obj(&[("story_id", "string"), ("analysis", "string")]),
        "product_rewrite" => obj(&[("story_id", "string"), ("body_md", "string")]),
        "product_plan" => obj(&[("story_id", "string"), ("plan_md", "string")]),
        "product_publish" => obj(&[
            ("story_id", "string"),
            ("kind", "string"),
            ("dry_run", "boolean"),
        ]),
        "git_pr" => obj(&[
            ("prs", "array"),
            ("opened", "boolean"),
            ("opened_count", "number"),
            ("title", "string"),
            ("description", "string"),
        ]),
        "self_improve" => obj(&[
            ("run_id", "string"),
            ("summary", "string"),
            ("offered", "number"),
            ("edits", "array"),
        ]),
        "canvas" => obj(&[("scene_id", "string"), ("summary", "string")]),
        "swarm_task" => obj(&[("task_id", "string"), ("title", "string")]),
        _ => None,
    }
}

fn all_templates() -> Vec<WorkflowTemplate> {
    let mut v = flow_templates();
    v.extend(game_templates());
    v
}

fn game_templates() -> Vec<WorkflowTemplate> {
    fn pipeline(game: &str, design: &str) -> WorkflowGraph {
        let node =
            |id: &str, kind: &str, name: &str, x: f64, params: serde_json::Value| WorkflowNode {
                id: id.into(),
                kind: kind.into(),
                name: name.into(),
                x,
                y: 70.0,
                params,
                retry: None,
            };
        let edge = |s: &str, t: &str| WorkflowEdge {
            id: format!("{s}-{t}"),
            source: s.into(),
            target: t.into(),
            condition: None,
        };
        WorkflowGraph {
            nodes: vec![
                node(
                    "trigger",
                    "manual_trigger",
                    "Start",
                    40.0,
                    serde_json::Value::Null,
                ),
                node(
                    "design",
                    "agent_prompt",
                    "Design game",
                    320.0,
                    serde_json::json!({ "prompt": design }),
                ),
                node(
                    "game",
                    "game_engine",
                    "Build game",
                    600.0,
                    serde_json::json!({ "game": game }),
                ),
                node(
                    "verify",
                    "verifier",
                    "Verify",
                    880.0,
                    serde_json::Value::Null,
                ),
            ],
            edges: vec![
                edge("trigger", "design"),
                edge("design", "game"),
                edge("game", "verify"),
            ],
        }
    }

    vec![
        WorkflowTemplate {
            id: "game-slots".into(),
            name: "Slots game".into(),
            description: "5×3 slot machine: agent designs the paytable & RTP, then the engine assembles and verifies it.".into(),
            instructions: String::new(),
            icon: "grid".into(),
            graph: pipeline(
                "slots",
                "Design a 5x3 slot game for the given theme: reel symbols, paytable, win lines, RTP ~96%, volatility, and a bonus feature. Return a structured spec.",
            ),
        },
        WorkflowTemplate {
            id: "game-crash".into(),
            name: "Crash game (Aviator style)".into(),
            description: "Aviator-style crash game: agent designs the multiplier curve & provably-fair RNG, then build & verify.".into(),
            instructions: String::new(),
            icon: "zap".into(),
            graph: pipeline(
                "crash",
                "Design an aviator-style crash game: the multiplier growth curve, a provably-fair RNG seed/commit scheme, auto-cashout rules, house edge ~3%, and max multiplier. Return a structured spec.",
            ),
        },
        WorkflowTemplate {
            id: "game-scratch".into(),
            name: "Scratch card".into(),
            description: "Scratch-card game: agent designs prize tiers & win probabilities, then build & verify.".into(),
            instructions: String::new(),
            icon: "ticket".into(),
            graph: pipeline(
                "scratch",
                "Design a scratch-card game: prize tiers and their win probabilities, panel layout, reveal mechanic, and RTP ~95%. Return a structured spec.",
            ),
        },
    ]
}

fn flow_templates() -> Vec<WorkflowTemplate> {
    let node = |id: &str, kind: &str, name: &str, x: f64, params: serde_json::Value| WorkflowNode {
        id: id.into(),
        kind: kind.into(),
        name: name.into(),
        x,
        y: 80.0,
        params,
        retry: None,
    };
    let edge = |s: &str, t: &str| WorkflowEdge {
        id: format!("{s}-{t}"),
        source: s.into(),
        target: t.into(),
        condition: None,
    };
    // A conditional edge: the target only runs when `cond` holds against the
    // source's output (ctx = { output, input, node, run }). Used to gate the PR
    // step on the review having passed.
    let edge_if = |s: &str, t: &str, cond: &str| WorkflowEdge {
        id: format!("{s}-{t}"),
        source: s.into(),
        target: t.into(),
        condition: Some(cond.into()),
    };
    let prepare = |goal: &str, x: f64| {
        node(
            "prepare",
            "agent_prompt",
            "Prepare relevant info",
            x,
            json!({ "prompt": format!(
                "{goal}\n\nFrom the input data, read the Jira ticket (if any), the working \
                 directory, and every 'relevant_info' path, plus the message and goals. Search \
                 the codebase for references. Produce a single consolidated brief: scope, where \
                 the code lives, acceptance criteria, and the goals to satisfy. This brief is \
                 passed to the following steps."
            ) }),
        )
    };
    // Loop body — REVIEW first, then FIX (design §E): the work already exists
    // from the upstream implement step, so each iteration reviews it, then fixes
    // the findings, repeating until the review passes. The reviewers mirror PR
    // review (design §F): per-lens provider sets + a summarizer. Scoring is a
    // generic, configurable severity→deduction guideline (design §G). `reviewers`
    // is a JSON array of { lens, providers[] (, instructions?) }.
    let fix_review_loop = |max: u64, threshold: u64, reviewers: serde_json::Value, x: f64| {
        node(
            "iterate",
            "loop",
            "Review → fix until passing",
            x,
            json!({
                "max_iterations": max,
                // Pass iff the review step (by name) cleared the threshold.
                "until": "steps.review.passed == true",
                "steps": [
                    { "kind": "review_run", "name": "review", "params": {
                        "threshold": threshold,
                        "reviewers": reviewers,
                        "summarizer": { "provider": "claude" },
                        // Generic scoring guideline — percent deducted per OPEN
                        // finding by severity (bug=critical, warn=high, info=low).
                        "scoring": { "bug": 10, "warn": 5, "info": 1 }
                    }},
                    { "kind": "agent_prompt", "name": "fix", "params": {
                        "prompt": "You are given the latest code review in the input (its findings, \
                                   score, and `passed`). If `passed` is true or there are no \
                                   findings, make NO changes. Otherwise address EVERY finding and \
                                   make all tests pass while satisfying the goals."
                    }}
                ]
            }),
        )
    };
    // A separate, terminal "offer improvements" block (design §I): after the
    // work + review loop, reflect on the session and OFFER skill/memory
    // improvements — queued for approval, never auto-applied. Placed BELOW the
    // post-loop x (y=300) because it shares that x with the `git_pr` node — the
    // two are PARALLEL branches off the loop (PR on pass, improvements always), so
    // they must not render stacked on top of each other (which hid the PR node).
    let offer_improvements = |x: f64| WorkflowNode {
        id: "improve".into(),
        kind: "self_improve".into(),
        name: "Offer improvements".into(),
        x,
        y: 300.0,
        params: Value::Null,
        retry: None,
    };

    vec![
        // 1) Writing tests for a story.
        WorkflowTemplate {
            id: "write-tests".into(),
            name: "Write tests for a story".into(),
            description: "Read the story & search references → write tests → multi-agent \
                          review-iterate until the score passes the threshold → open the PR \
                          automatically on pass (the review IS the approval). Provide repo_id \
                          (and base) in the run input."
                .into(),
            instructions: String::new(),
            icon: "check-square".into(),
            graph: WorkflowGraph {
                nodes: vec![
                    node("trigger", "manual_trigger", "Start", 40.0, Value::Null),
                    prepare("You are preparing context to WRITE TESTS.", 300.0),
                    node("implement", "agent_prompt", "Write tests", 600.0, json!({
                        "prompt": "Using the brief, implement comprehensive tests (happy path, \
                                   meaningful validations, realistic errors). Run the suite and make them pass."
                    })),
                    fix_review_loop(
                        3,
                        80,
                        json!([
                            { "lens": "correctness-review", "providers": ["claude", "codex"] },
                            { "lens": "test-review", "providers": ["claude"] }
                        ]),
                        900.0,
                    ),
                    node("pr", "git_pr", "Open PR (on pass)", 1300.0, json!({ "open": true })),
                    offer_improvements(1300.0),
                ],
                edges: vec![
                    edge("trigger", "prepare"),
                    edge("prepare", "implement"),
                    edge("implement", "iterate"),
                    // Open the PR only when the review→fix loop passed.
                    edge_if("iterate", "pr", "output.satisfied == true"),
                    // Offer improvements after the loop, pass or fail.
                    edge("iterate", "improve"),
                ],
            },
        },
        // 2) Implementing a feature from a story.
        WorkflowTemplate {
            id: "implement-feature".into(),
            name: "Implement a feature from a story".into(),
            description: "Analyze the story → search references → implement → tests → multi-agent \
                          review-iterate until passing → open the PR automatically on pass (the \
                          review IS the approval). Provide repo_id and story_id in the run input."
                .into(),
            instructions: String::new(),
            icon: "command".into(),
            graph: WorkflowGraph {
                nodes: vec![
                    node("trigger", "manual_trigger", "Start", 40.0, Value::Null),
                    node("analyze", "product_analyze", "Analyze story", 300.0, Value::Null),
                    prepare("You are preparing context to IMPLEMENT a feature.", 600.0),
                    node("implement", "agent_prompt", "Implement", 900.0, json!({
                        "prompt": "Using the analysis + brief, implement the feature and its tests. \
                                   Run the suite and make it pass."
                    })),
                    fix_review_loop(
                        4,
                        80,
                        json!([
                            { "lens": "correctness-review", "providers": ["claude", "codex"] },
                            { "lens": "security-review", "providers": ["codex"] },
                            { "lens": "test-review", "providers": ["claude"] }
                        ]),
                        1200.0,
                    ),
                    node("pr", "git_pr", "Open PR (on pass)", 1600.0, json!({ "open": true })),
                    offer_improvements(1600.0),
                ],
                edges: vec![
                    edge("trigger", "analyze"),
                    edge("analyze", "prepare"),
                    edge("prepare", "implement"),
                    edge("implement", "iterate"),
                    // Open the PR only when the review→fix loop passed.
                    edge_if("iterate", "pr", "output.satisfied == true"),
                    // Offer improvements after the loop, pass or fail.
                    edge("iterate", "improve"),
                ],
            },
        },
        // 3) PO discovery → diagram → review → refine → RFC/Jira.
        WorkflowTemplate {
            id: "po-lifecycle".into(),
            name: "PO discovery → RFC/Jira".into(),
            description: "Discovery → diagram → review → refine → publication preview → human approval → publish. \
                          Before running, configure story_id on Refine and Preview, and account plus Confluence space \
                          (or Jira project) on Preview. Publication only follows approval of that exact preview."
                .into(),
            instructions: String::new(),
            icon: "compass".into(),
            graph: WorkflowGraph {
                nodes: vec![
                    node("trigger", "manual_trigger", "Start", 40.0, Value::Null),
                    node("discovery", "agent_prompt", "Discovery draft", 300.0, json!({
                        "prompt": "Expand the idea/message in the input into a structured product \
                                   draft: problem, target users, value, scope, out-of-scope, risks, \
                                   and open questions."
                    })),
                    node("diagram", "canvas", "Diagram", 600.0, json!({
                        "prompt": "Diagram the proposed solution flow described above.",
                        "mode": "mermaid"
                    })),
                    node("review1", "human_approval", "Review discovery + diagram", 900.0, json!({
                        "prompt": "Review the discovery draft and the diagram."
                    })),
                    node("refine", "product_rewrite", "Refine + attach info", 1200.0, json!({"persist":true})),
                    node("preview", "product_publish", "Preview — configure account/destination", 1500.0, json!({"kind":"rfc","dry_run":true})),
                    node("review2", "human_approval", "Review publication content and destination", 1800.0, json!({
                        "prompt": "Review the full publication title, content, account and destination. Approve to publish this snapshot."
                    })),
                    node("publish", "product_publish", "Publish approved snapshot", 2100.0, json!({
                        "dry_run": false
                    })),
                ],
                edges: vec![
                    edge("trigger", "discovery"),
                    edge("discovery", "diagram"),
                    edge("diagram", "review1"),
                    edge("review1", "refine"),
                    edge("refine", "preview"),
                    edge("preview", "review2"),
                    edge("review2", "publish"),
                ],
            },
        },
        // 4) UI test authoring: story → app-fetched Jira context → write UI
        // tests → review-fix loop → PR on pass → final report (both branches).
        WorkflowTemplate {
            id: "ui-test-authoring".into(),
            name: "UI test authoring".into(),
            description: "Story → app-fetched Jira context → write UI tests → review-fix loop \
                          until green → PR on pass → final report. Bind a Slack channel or run \
                          with a prompt."
                .into(),
            instructions: "# Standing instructions — UI test authoring\n\
                - Tests are Playwright specs; follow the repo's existing spec layout and naming.\n\
                - Never sleep-poll; use Playwright auto-waiting and web-first assertions.\n\
                - Selectors: prefer role/test-id selectors over CSS/text.\n\
                - Each spec must be independently runnable and idempotent.\n\
                - Run ONLY the specs you created or changed — never the full suite.\n\
                - If a jira-<KEY>.md exists in the context dir, it is the requirements source of truth.\n\
                - Write your step handoff file before finishing (path given in your prompt)."
                .into(),
            icon: "check-square".into(),
            graph: WorkflowGraph {
                nodes: vec![
                    node("trigger", "manual_trigger", "Start", 40.0, Value::Null),
                    node("prep", "prepare_context", "Prepare relevant data", 300.0, json!({
                        "prompt": "Analyze the story and the codebase. If a jira-<KEY>.md file \
                                   exists in the context directory it is the source of truth for \
                                   requirements — read it fully (description AND comments). \
                                   Produce a test plan: what to cover, where the tests live, exact \
                                   conventions to follow per instructions.md."
                    })),
                    node("implement", "agent_prompt", "Write UI tests", 600.0, json!({
                        "prompt": "Write the UI tests per the test plan, following instructions.md \
                                   by the letter. Run only the specs you created/changed and make \
                                   them pass."
                    })),
                    fix_review_loop(
                        3,
                        80,
                        json!([
                            { "lens": "correctness-review", "providers": ["claude"] },
                            { "lens": "test-review", "providers": ["claude"] }
                        ]),
                        900.0,
                    ),
                    node("pr", "git_pr", "Open PR (on pass)", 1300.0, json!({ "open": true })),
                    node("report", "agent_prompt", "Final report", 1600.0, json!({
                        "prompt": "Write the final run report: what was requested, what was \
                                   implemented (files/specs), the final suite result, and PR links \
                                   from the input if present. If the review loop did not pass, \
                                   state exactly what is still failing. This report is the run's \
                                   final output."
                    })),
                    offer_improvements(1300.0),
                ],
                edges: vec![
                    edge("trigger", "prep"),
                    edge("prep", "implement"),
                    edge("implement", "iterate"),
                    // Open the PR only when the review→fix loop passed.
                    edge_if("iterate", "pr", "output.satisfied == true"),
                    // `report` MUST remain the run's LAST content-bearing step: on
                    // success it becomes final-output.md (workflow_context.rs's
                    // `content_step` is overwritten by every non-utility step that
                    // runs, last one wins — see `write_final_output`). This edge is
                    // what forces `report` to execution-order after `improve`
                    // (`self_improve` is content-bearing too, and both `report` and
                    // `improve` are otherwise parallel branches off `iterate`).
                    // Deleting this edge would silently make the self-improve offer
                    // the run's deliverable instead of the report.
                    edge("pr", "report"),
                    // The final report always runs, even when the loop didn't pass.
                    edge("iterate", "report"),
                    // Offer improvements after the loop, pass or fail.
                    edge("iterate", "improve"),
                ],
            },
        },
        // 5) API acceptance test authoring: same shape as UI test authoring,
        // targeting the acceptance-test framework's Gateway/ServiceLocator layers.
        WorkflowTemplate {
            id: "api-acceptance-test-authoring".into(),
            name: "API acceptance test authoring".into(),
            description: "Story → app-fetched Jira context → write API acceptance tests → \
                          review-fix loop until green → PR on pass → final report. Bind a Slack \
                          channel or run with a prompt."
                .into(),
            instructions: "# Standing instructions — API acceptance test authoring\n\
                - Follow the acceptance-test framework's two layers strictly: Gateway APIs for \
                player-behavior flows, ServiceLocator for internal service features.\n\
                - Keep API-call code and validation/assertion code in their designated layers.\n\
                - Reuse existing player-creation / balance helpers; never duplicate setup utilities.\n\
                - Tests must be independently runnable and leave no dirty state.\n\
                - Run ONLY the tests you created or changed — never the full suite.\n\
                - If a jira-<KEY>.md exists in the context dir, it is the requirements source of truth.\n\
                - Write your step handoff file before finishing (path given in your prompt)."
                .into(),
            icon: "send".into(),
            graph: WorkflowGraph {
                nodes: vec![
                    node("trigger", "manual_trigger", "Start", 40.0, Value::Null),
                    node("prep", "prepare_context", "Prepare relevant data", 300.0, json!({
                        "prompt": "Analyze the story and the codebase. If a jira-<KEY>.md file \
                                   exists in the context directory it is the source of truth for \
                                   requirements — read it fully (description AND comments). \
                                   Produce a test plan: what to cover, where the tests live, exact \
                                   conventions to follow per instructions.md."
                    })),
                    node("implement", "agent_prompt", "Write API acceptance tests", 600.0, json!({
                        "prompt": "Write the API acceptance tests per the test plan, following \
                                   instructions.md by the letter. Run only the specs you \
                                   created/changed and make them pass."
                    })),
                    fix_review_loop(
                        3,
                        80,
                        json!([
                            { "lens": "correctness-review", "providers": ["claude"] },
                            { "lens": "test-review", "providers": ["claude"] }
                        ]),
                        900.0,
                    ),
                    node("pr", "git_pr", "Open PR (on pass)", 1300.0, json!({ "open": true })),
                    node("report", "agent_prompt", "Final report", 1600.0, json!({
                        "prompt": "Write the final run report: what was requested, what was \
                                   implemented (files/specs), the final suite result, and PR links \
                                   from the input if present. If the review loop did not pass, \
                                   state exactly what is still failing. This report is the run's \
                                   final output."
                    })),
                    offer_improvements(1300.0),
                ],
                edges: vec![
                    edge("trigger", "prep"),
                    edge("prep", "implement"),
                    edge("implement", "iterate"),
                    // Open the PR only when the review→fix loop passed.
                    edge_if("iterate", "pr", "output.satisfied == true"),
                    // `report` MUST remain the run's LAST content-bearing step: on
                    // success it becomes final-output.md (workflow_context.rs's
                    // `content_step` is overwritten by every non-utility step that
                    // runs, last one wins — see `write_final_output`). This edge is
                    // what forces `report` to execution-order after `improve`
                    // (`self_improve` is content-bearing too, and both `report` and
                    // `improve` are otherwise parallel branches off `iterate`).
                    // Deleting this edge would silently make the self-improve offer
                    // the run's deliverable instead of the report.
                    edge("pr", "report"),
                    // The final report always runs, even when the loop didn't pass.
                    edge("iterate", "report"),
                    // Offer improvements after the loop, pass or fail.
                    edge("iterate", "improve"),
                ],
            },
        },
    ]
}

mod expression {
//! A tiny, safe expression language for the workflow engine.
//!
//! Used by **edge conditions** (branching), the `condition` / `loop` nodes, and
//! `{{ … }}` **templating**. It is pure (no I/O, no async, no `eval`-style code
//! execution) and evaluated against a `serde_json::Value` context — typically
//! `{ "input": …, "output": …, "node": {…}, "run": {…}, "nodes": {id: out} }`.
//!
//! Grammar (loosest → tightest binding):
//! ```text
//! expr   := or
//! or     := and ('||' and)*
//! and    := cmp ('&&' cmp)*
//! cmp    := rel (('==' | '!=') rel)*
//! rel    := member (('<' | '<=' | '>' | '>=') member)*
//! member := add (('contains' | 'in') add)*
//! add    := mul (('+' | '-') mul)*
//! mul    := unary (('*' | '/' | '%') unary)*
//! unary  := ('!' | '-') unary | primary
//! primary:= number | string | 'true' | 'false' | 'null'
//!         | ident '(' args ')'        ; function call
//!         | path                       ; ident ('.' ident | '[' expr ']')*
//!         | '(' expr ')'
//! ```
//!
//! `contains` and `in` are reserved infix operators (so they cannot be used as
//! bare path keys). Functions: `len`, `lower`, `upper`, `default`, `has`, `int`,
//! `float`, `str`, `bool`, `not`.
//!
//! Missing path segments resolve to `null` (never an error) so `default()` and
//! conditions over absent fields behave predictably. Division / modulo by zero
//! is an evaluation error.

use serde_json::Value;
use std::fmt;

/// An expression parse or evaluation failure.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ExprError {
    Parse(String),
    Eval(String),
}

impl fmt::Display for ExprError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            ExprError::Parse(m) => write!(f, "expr parse error: {m}"),
            ExprError::Eval(m) => write!(f, "expr eval error: {m}"),
        }
    }
}
impl std::error::Error for ExprError {}

// ---------------------------------------------------------------------------
// Public API
// ---------------------------------------------------------------------------

/// Validate syntax without evaluating dynamic references against invented data.
pub fn validate(src: &str) -> Result<(), ExprError> {
    let toks = lex(src)?;
    let mut parser = Parser::new(toks);
    parser.parse_expr()?;
    parser.expect_eof()
}

/// Parse and evaluate `src` against `ctx`, returning the resulting JSON value.
pub fn eval(src: &str, ctx: &Value) -> Result<Value, ExprError> {
    let toks = lex(src)?;
    let mut p = Parser::new(toks);
    let ast = p.parse_expr()?;
    p.expect_eof()?;
    eval_ast(&ast, ctx)
}

/// Evaluate `src` to a boolean using truthiness. Any parse or eval error yields
/// `false` — callers (edge conditions) treat a broken/unmet condition as "do not
/// take this edge" rather than crashing the run.
pub fn eval_bool(src: &str, ctx: &Value) -> bool {
    match eval(src, ctx) {
        Ok(v) => truthy(&v),
        Err(_) => false,
    }
}

/// Render a template, replacing every `{{ expr }}` with the stringified result of
/// evaluating `expr` against `ctx`. Text outside `{{ … }}` is copied verbatim, so
/// the legacy `{key}` substitution can run first/independently. An expression that
/// fails to evaluate is replaced with an empty string.
pub fn render_template(tmpl: &str, ctx: &Value) -> String {
    let mut out = String::with_capacity(tmpl.len());
    let bytes = tmpl.as_bytes();
    let mut i = 0;
    while i < tmpl.len() {
        if i + 1 < tmpl.len() && bytes[i] == b'{' && bytes[i + 1] == b'{' {
            if let Some(close) = tmpl[i + 2..].find("}}") {
                let inner = &tmpl[i + 2..i + 2 + close];
                if let Ok(v) = eval(inner.trim(), ctx) {
                    out.push_str(&stringify(&v));
                }
                i = i + 2 + close + 2;
                continue;
            }
        }
        // copy one UTF-8 char
        let ch = tmpl[i..].chars().next().unwrap();
        out.push(ch);
        i += ch.len_utf8();
    }
    out
}

/// JSON truthiness: bool→self, null→false, number→`!=0`, string→non-empty,
/// array/object→non-empty.
pub fn truthy(v: &Value) -> bool {
    match v {
        Value::Bool(b) => *b,
        Value::Null => false,
        Value::Number(n) => n.as_f64().map(|f| f != 0.0).unwrap_or(false),
        Value::String(s) => !s.is_empty(),
        Value::Array(a) => !a.is_empty(),
        Value::Object(o) => !o.is_empty(),
    }
}

/// Stringify a value for templating: strings as-is (no quotes), everything else
/// as compact JSON.
fn stringify(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        Value::Null => String::new(),
        other => serde_json::to_string(other).unwrap_or_default(),
    }
}

// ---------------------------------------------------------------------------
// Lexer
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, PartialEq)]
enum Tok {
    Num(f64, bool), // value, is_integer
    Str(String),
    Ident(String),
    True,
    False,
    Null,
    Contains,
    In,
    LParen,
    RParen,
    LBracket,
    RBracket,
    Comma,
    Dot,
    Plus,
    Minus,
    Star,
    Slash,
    Percent,
    EqEq,
    NotEq,
    Lt,
    Le,
    Gt,
    Ge,
    AndAnd,
    OrOr,
    Bang,
}

fn lex(src: &str) -> Result<Vec<Tok>, ExprError> {
    let chars: Vec<char> = src.chars().collect();
    let mut out = Vec::new();
    let mut i = 0;
    while i < chars.len() {
        let c = chars[i];
        match c {
            ' ' | '\t' | '\n' | '\r' => i += 1,
            '(' => {
                out.push(Tok::LParen);
                i += 1;
            }
            ')' => {
                out.push(Tok::RParen);
                i += 1;
            }
            '[' => {
                out.push(Tok::LBracket);
                i += 1;
            }
            ']' => {
                out.push(Tok::RBracket);
                i += 1;
            }
            ',' => {
                out.push(Tok::Comma);
                i += 1;
            }
            '.' => {
                out.push(Tok::Dot);
                i += 1;
            }
            '+' => {
                out.push(Tok::Plus);
                i += 1;
            }
            '-' => {
                out.push(Tok::Minus);
                i += 1;
            }
            '*' => {
                out.push(Tok::Star);
                i += 1;
            }
            '/' => {
                out.push(Tok::Slash);
                i += 1;
            }
            '%' => {
                out.push(Tok::Percent);
                i += 1;
            }
            '=' => {
                if chars.get(i + 1) == Some(&'=') {
                    out.push(Tok::EqEq);
                    i += 2;
                } else {
                    return Err(ExprError::Parse("'=' must be '=='".into()));
                }
            }
            '!' => {
                if chars.get(i + 1) == Some(&'=') {
                    out.push(Tok::NotEq);
                    i += 2;
                } else {
                    out.push(Tok::Bang);
                    i += 1;
                }
            }
            '<' => {
                if chars.get(i + 1) == Some(&'=') {
                    out.push(Tok::Le);
                    i += 2;
                } else {
                    out.push(Tok::Lt);
                    i += 1;
                }
            }
            '>' => {
                if chars.get(i + 1) == Some(&'=') {
                    out.push(Tok::Ge);
                    i += 2;
                } else {
                    out.push(Tok::Gt);
                    i += 1;
                }
            }
            '&' => {
                if chars.get(i + 1) == Some(&'&') {
                    out.push(Tok::AndAnd);
                    i += 2;
                } else {
                    return Err(ExprError::Parse("'&' must be '&&'".into()));
                }
            }
            '|' => {
                if chars.get(i + 1) == Some(&'|') {
                    out.push(Tok::OrOr);
                    i += 2;
                } else {
                    return Err(ExprError::Parse("'|' must be '||'".into()));
                }
            }
            '\'' | '"' => {
                let quote = c;
                i += 1;
                let mut s = String::new();
                let mut closed = false;
                while i < chars.len() {
                    let d = chars[i];
                    if d == '\\' {
                        // escape next char
                        if let Some(&n) = chars.get(i + 1) {
                            let mapped = match n {
                                'n' => '\n',
                                't' => '\t',
                                'r' => '\r',
                                other => other,
                            };
                            s.push(mapped);
                            i += 2;
                            continue;
                        }
                    }
                    if d == quote {
                        closed = true;
                        i += 1;
                        break;
                    }
                    s.push(d);
                    i += 1;
                }
                if !closed {
                    return Err(ExprError::Parse("unterminated string".into()));
                }
                out.push(Tok::Str(s));
            }
            '0'..='9' => {
                let start = i;
                let mut is_int = true;
                while i < chars.len() && (chars[i].is_ascii_digit() || chars[i] == '.') {
                    if chars[i] == '.' {
                        is_int = false;
                    }
                    i += 1;
                }
                let lit: String = chars[start..i].iter().collect();
                let val: f64 = lit
                    .parse()
                    .map_err(|_| ExprError::Parse(format!("bad number '{lit}'")))?;
                out.push(Tok::Num(val, is_int));
            }
            c if c.is_alphabetic() || c == '_' => {
                let start = i;
                while i < chars.len() && (chars[i].is_alphanumeric() || chars[i] == '_') {
                    i += 1;
                }
                let word: String = chars[start..i].iter().collect();
                match word.as_str() {
                    "true" => out.push(Tok::True),
                    "false" => out.push(Tok::False),
                    "null" => out.push(Tok::Null),
                    "contains" => out.push(Tok::Contains),
                    "in" => out.push(Tok::In),
                    _ => out.push(Tok::Ident(word)),
                }
            }
            other => return Err(ExprError::Parse(format!("unexpected character '{other}'"))),
        }
    }
    Ok(out)
}

// ---------------------------------------------------------------------------
// AST + parser
// ---------------------------------------------------------------------------

#[derive(Debug, Clone)]
enum Seg {
    Key(String),
    Index(Box<Ast>),
}

#[derive(Debug, Clone)]
enum Ast {
    Lit(Value),
    Path(Vec<Seg>),
    Unary(char, Box<Ast>),
    Bin(BinOp, Box<Ast>, Box<Ast>),
    Call(String, Vec<Ast>),
}

#[derive(Debug, Clone, Copy, PartialEq)]
enum BinOp {
    Or,
    And,
    Eq,
    Ne,
    Lt,
    Le,
    Gt,
    Ge,
    Contains,
    In,
    Add,
    Sub,
    Mul,
    Div,
    Rem,
}

/// Deepest prefix-operator / `(` / call-argument / index nesting the parser
/// accepts. The parser, the evaluator and the boxed `Ast`'s drop all recurse
/// once per level, so an unbounded `!!!…true` or `((((…` (stored by any
/// workflow editor, validated on every save) overflowed the 2 MiB tokio stack
/// and aborted the daemon. Real conditions nest a handful of levels.
const MAX_DEPTH: usize = 64;
/// Most binary operators one expression may chain. A left-associative chain
/// (`a+a+a…`) builds an `Ast` as deep as it is long, which the evaluator and
/// the drop then recurse through — the same overflow by another shape.
const MAX_BINARY_OPS: usize = 1024;

struct Parser {
    toks: Vec<Tok>,
    pos: usize,
    /// Current nesting depth (see [`MAX_DEPTH`]).
    depth: usize,
    /// Binary operators parsed so far (see [`MAX_BINARY_OPS`]).
    ops: usize,
}

impl Parser {
    fn new(toks: Vec<Tok>) -> Self {
        Parser {
            toks,
            pos: 0,
            depth: 0,
            ops: 0,
        }
    }
    /// Enter one nesting level; pair with [`Parser::leave`].
    fn enter(&mut self) -> Result<(), ExprError> {
        self.depth += 1;
        if self.depth > MAX_DEPTH {
            return Err(ExprError::Parse("expression nests too deeply".into()));
        }
        Ok(())
    }
    fn leave(&mut self) {
        self.depth -= 1;
    }
    /// Run `f` one nesting level deeper.
    fn nested<T>(
        &mut self,
        f: impl FnOnce(&mut Self) -> Result<T, ExprError>,
    ) -> Result<T, ExprError> {
        self.enter()?;
        let out = f(self);
        self.leave();
        out
    }
    /// Count one binary operator against [`MAX_BINARY_OPS`].
    fn count_op(&mut self) -> Result<(), ExprError> {
        self.ops += 1;
        if self.ops > MAX_BINARY_OPS {
            return Err(ExprError::Parse("expression is too long".into()));
        }
        Ok(())
    }
    fn peek(&self) -> Option<&Tok> {
        self.toks.get(self.pos)
    }
    fn bump(&mut self) -> Option<Tok> {
        let t = self.toks.get(self.pos).cloned();
        if t.is_some() {
            self.pos += 1;
        }
        t
    }
    fn eat(&mut self, t: &Tok) -> bool {
        if self.peek() == Some(t) {
            self.pos += 1;
            true
        } else {
            false
        }
    }
    fn expect_eof(&self) -> Result<(), ExprError> {
        if self.pos == self.toks.len() {
            Ok(())
        } else {
            Err(ExprError::Parse(format!(
                "trailing tokens after expression ({} left)",
                self.toks.len() - self.pos
            )))
        }
    }

    fn parse_expr(&mut self) -> Result<Ast, ExprError> {
        self.parse_or()
    }

    fn parse_or(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_and()?;
        while self.eat(&Tok::OrOr) {
            self.count_op()?;
            let right = self.parse_and()?;
            left = Ast::Bin(BinOp::Or, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_and(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_cmp()?;
        while self.eat(&Tok::AndAnd) {
            self.count_op()?;
            let right = self.parse_cmp()?;
            left = Ast::Bin(BinOp::And, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_cmp(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_rel()?;
        loop {
            let op = match self.peek() {
                Some(Tok::EqEq) => BinOp::Eq,
                Some(Tok::NotEq) => BinOp::Ne,
                _ => break,
            };
            self.pos += 1;
            self.count_op()?;
            let right = self.parse_rel()?;
            left = Ast::Bin(op, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_rel(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_member()?;
        loop {
            let op = match self.peek() {
                Some(Tok::Lt) => BinOp::Lt,
                Some(Tok::Le) => BinOp::Le,
                Some(Tok::Gt) => BinOp::Gt,
                Some(Tok::Ge) => BinOp::Ge,
                _ => break,
            };
            self.pos += 1;
            self.count_op()?;
            let right = self.parse_member()?;
            left = Ast::Bin(op, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_member(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_add()?;
        loop {
            let op = match self.peek() {
                Some(Tok::Contains) => BinOp::Contains,
                Some(Tok::In) => BinOp::In,
                _ => break,
            };
            self.pos += 1;
            self.count_op()?;
            let right = self.parse_add()?;
            left = Ast::Bin(op, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_add(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_mul()?;
        loop {
            let op = match self.peek() {
                Some(Tok::Plus) => BinOp::Add,
                Some(Tok::Minus) => BinOp::Sub,
                _ => break,
            };
            self.pos += 1;
            self.count_op()?;
            let right = self.parse_mul()?;
            left = Ast::Bin(op, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_mul(&mut self) -> Result<Ast, ExprError> {
        let mut left = self.parse_unary()?;
        loop {
            let op = match self.peek() {
                Some(Tok::Star) => BinOp::Mul,
                Some(Tok::Slash) => BinOp::Div,
                Some(Tok::Percent) => BinOp::Rem,
                _ => break,
            };
            self.pos += 1;
            self.count_op()?;
            let right = self.parse_unary()?;
            left = Ast::Bin(op, Box::new(left), Box::new(right));
        }
        Ok(left)
    }
    fn parse_unary(&mut self) -> Result<Ast, ExprError> {
        match self.peek() {
            Some(Tok::Bang) => {
                self.pos += 1;
                let inner = self.nested(Self::parse_unary)?;
                Ok(Ast::Unary('!', Box::new(inner)))
            }
            Some(Tok::Minus) => {
                self.pos += 1;
                let inner = self.nested(Self::parse_unary)?;
                Ok(Ast::Unary('-', Box::new(inner)))
            }
            _ => self.parse_primary(),
        }
    }
    fn parse_primary(&mut self) -> Result<Ast, ExprError> {
        match self.bump() {
            Some(Tok::Num(v, is_int)) => Ok(Ast::Lit(num_value(v, is_int))),
            Some(Tok::Str(s)) => Ok(Ast::Lit(Value::String(s))),
            Some(Tok::True) => Ok(Ast::Lit(Value::Bool(true))),
            Some(Tok::False) => Ok(Ast::Lit(Value::Bool(false))),
            Some(Tok::Null) => Ok(Ast::Lit(Value::Null)),
            Some(Tok::LParen) => {
                let inner = self.nested(Self::parse_expr)?;
                if !self.eat(&Tok::RParen) {
                    return Err(ExprError::Parse("expected ')'".into()));
                }
                Ok(inner)
            }
            Some(Tok::Ident(name)) => {
                // function call?
                if self.eat(&Tok::LParen) {
                    let mut args = Vec::new();
                    if self.peek() != Some(&Tok::RParen) {
                        loop {
                            args.push(self.nested(Self::parse_expr)?);
                            if self.eat(&Tok::Comma) {
                                continue;
                            }
                            break;
                        }
                    }
                    if !self.eat(&Tok::RParen) {
                        return Err(ExprError::Parse("expected ')' after args".into()));
                    }
                    Ok(Ast::Call(name, args))
                } else {
                    // path: name ('.' key | '[' expr ']')*
                    let mut segs = vec![Seg::Key(name)];
                    self.parse_path_tail(&mut segs)?;
                    Ok(Ast::Path(segs))
                }
            }
            other => Err(ExprError::Parse(format!("unexpected token {other:?}"))),
        }
    }
    fn parse_path_tail(&mut self, segs: &mut Vec<Seg>) -> Result<(), ExprError> {
        loop {
            if self.eat(&Tok::Dot) {
                match self.bump() {
                    Some(Tok::Ident(k)) => segs.push(Seg::Key(k)),
                    // allow reserved words as keys after a dot (e.g. .in)
                    Some(Tok::In) => segs.push(Seg::Key("in".into())),
                    Some(Tok::Contains) => segs.push(Seg::Key("contains".into())),
                    _ => return Err(ExprError::Parse("expected key after '.'".into())),
                }
            } else if self.eat(&Tok::LBracket) {
                let idx = self.nested(Self::parse_expr)?;
                if !self.eat(&Tok::RBracket) {
                    return Err(ExprError::Parse("expected ']'".into()));
                }
                segs.push(Seg::Index(Box::new(idx)));
            } else {
                break;
            }
        }
        Ok(())
    }
}

fn num_value(v: f64, is_int: bool) -> Value {
    if is_int && v.fract() == 0.0 && v.abs() < 9.007e15 {
        Value::Number((v as i64).into())
    } else {
        serde_json::Number::from_f64(v)
            .map(Value::Number)
            .unwrap_or(Value::Null)
    }
}

// ---------------------------------------------------------------------------
// Evaluator
// ---------------------------------------------------------------------------

fn eval_ast(ast: &Ast, ctx: &Value) -> Result<Value, ExprError> {
    match ast {
        Ast::Lit(v) => Ok(v.clone()),
        Ast::Path(segs) => Ok(resolve_path(segs, ctx)?),
        Ast::Unary(op, e) => {
            let v = eval_ast(e, ctx)?;
            match op {
                '!' => Ok(Value::Bool(!truthy(&v))),
                '-' => {
                    let n = as_f64(&v)
                        .ok_or_else(|| ExprError::Eval("unary '-' on non-number".into()))?;
                    Ok(num_value(-n, v.is_i64() || v.is_u64()))
                }
                _ => unreachable!(),
            }
        }
        Ast::Bin(op, l, r) => eval_bin(*op, l, r, ctx),
        Ast::Call(name, args) => eval_call(name, args, ctx),
    }
}

fn resolve_path(segs: &[Seg], ctx: &Value) -> Result<Value, ExprError> {
    let mut cur = ctx;
    for seg in segs {
        match seg {
            Seg::Key(k) => match cur {
                Value::Object(m) => {
                    cur = m.get(k).unwrap_or(&Value::Null);
                }
                _ => return Ok(Value::Null),
            },
            Seg::Index(e) => {
                let idx = eval_ast(e, ctx)?;
                match (cur, &idx) {
                    (Value::Array(a), Value::Number(n)) => {
                        let i = n.as_i64().unwrap_or(-1);
                        if i < 0 {
                            return Ok(Value::Null);
                        }
                        cur = a.get(i as usize).unwrap_or(&Value::Null);
                    }
                    (Value::Object(m), Value::String(s)) => {
                        cur = m.get(s).unwrap_or(&Value::Null);
                    }
                    _ => return Ok(Value::Null),
                }
            }
        }
    }
    Ok(cur.clone())
}

fn eval_bin(op: BinOp, l: &Ast, r: &Ast, ctx: &Value) -> Result<Value, ExprError> {
    // Short-circuit boolean ops.
    match op {
        BinOp::And => {
            let lv = eval_ast(l, ctx)?;
            if !truthy(&lv) {
                return Ok(Value::Bool(false));
            }
            return Ok(Value::Bool(truthy(&eval_ast(r, ctx)?)));
        }
        BinOp::Or => {
            let lv = eval_ast(l, ctx)?;
            if truthy(&lv) {
                return Ok(Value::Bool(true));
            }
            return Ok(Value::Bool(truthy(&eval_ast(r, ctx)?)));
        }
        _ => {}
    }
    let a = eval_ast(l, ctx)?;
    let b = eval_ast(r, ctx)?;
    match op {
        BinOp::Eq => Ok(Value::Bool(json_eq(&a, &b))),
        BinOp::Ne => Ok(Value::Bool(!json_eq(&a, &b))),
        BinOp::Lt | BinOp::Le | BinOp::Gt | BinOp::Ge => {
            let ord = compare(&a, &b)?;
            let res = match op {
                BinOp::Lt => ord == std::cmp::Ordering::Less,
                BinOp::Le => ord != std::cmp::Ordering::Greater,
                BinOp::Gt => ord == std::cmp::Ordering::Greater,
                BinOp::Ge => ord != std::cmp::Ordering::Less,
                _ => unreachable!(),
            };
            Ok(Value::Bool(res))
        }
        BinOp::Contains => Ok(Value::Bool(contains(&a, &b))),
        BinOp::In => Ok(Value::Bool(contains(&b, &a))),
        BinOp::Add => add(&a, &b),
        BinOp::Sub => arith(&a, &b, |x, y| x - y),
        BinOp::Mul => arith(&a, &b, |x, y| x * y),
        BinOp::Div => {
            let y = as_f64(&b).ok_or_else(|| ExprError::Eval("'/' on non-number".into()))?;
            if y == 0.0 {
                return Err(ExprError::Eval("division by zero".into()));
            }
            arith(&a, &b, |x, y| x / y)
        }
        BinOp::Rem => {
            let y = as_f64(&b).ok_or_else(|| ExprError::Eval("'%' on non-number".into()))?;
            if y == 0.0 {
                return Err(ExprError::Eval("modulo by zero".into()));
            }
            arith(&a, &b, |x, y| x % y)
        }
        BinOp::And | BinOp::Or => unreachable!(),
    }
}

fn eval_call(name: &str, args: &[Ast], ctx: &Value) -> Result<Value, ExprError> {
    let argv: Result<Vec<Value>, ExprError> = args.iter().map(|a| eval_ast(a, ctx)).collect();
    let argv = argv?;
    let arity = |n: usize| {
        if argv.len() == n {
            Ok(())
        } else {
            Err(ExprError::Eval(format!(
                "{name}() expects {n} arg(s), got {}",
                argv.len()
            )))
        }
    };
    match name {
        "len" => {
            arity(1)?;
            let n = match &argv[0] {
                Value::String(s) => s.chars().count(),
                Value::Array(a) => a.len(),
                Value::Object(o) => o.len(),
                _ => return Err(ExprError::Eval("len() expects string/array/object".into())),
            };
            Ok(Value::Number(n.into()))
        }
        "lower" => {
            arity(1)?;
            Ok(Value::String(stringify(&argv[0]).to_lowercase()))
        }
        "upper" => {
            arity(1)?;
            Ok(Value::String(stringify(&argv[0]).to_uppercase()))
        }
        "default" => {
            arity(2)?;
            Ok(if argv[0].is_null() {
                argv[1].clone()
            } else {
                argv[0].clone()
            })
        }
        "has" => {
            arity(1)?;
            Ok(Value::Bool(!argv[0].is_null()))
        }
        "not" => {
            arity(1)?;
            Ok(Value::Bool(!truthy(&argv[0])))
        }
        "bool" => {
            arity(1)?;
            Ok(Value::Bool(truthy(&argv[0])))
        }
        "int" => {
            arity(1)?;
            let n = coerce_f64(&argv[0]).ok_or_else(|| ExprError::Eval("int() bad arg".into()))?;
            Ok(Value::Number((n.trunc() as i64).into()))
        }
        "float" => {
            arity(1)?;
            let n =
                coerce_f64(&argv[0]).ok_or_else(|| ExprError::Eval("float() bad arg".into()))?;
            Ok(serde_json::Number::from_f64(n)
                .map(Value::Number)
                .unwrap_or(Value::Null))
        }
        "str" => {
            arity(1)?;
            Ok(Value::String(stringify(&argv[0])))
        }
        _ => Err(ExprError::Eval(format!("unknown function '{name}'"))),
    }
}

fn json_eq(a: &Value, b: &Value) -> bool {
    match (a, b) {
        (Value::Number(_), Value::Number(_)) => a
            .as_f64()
            .zip(b.as_f64())
            .map(|(x, y)| x == y)
            .unwrap_or(false),
        _ => a == b,
    }
}

fn as_f64(v: &Value) -> Option<f64> {
    v.as_f64()
}

/// Coerce numbers and numeric strings to f64 (for `int()`/`float()`).
fn coerce_f64(v: &Value) -> Option<f64> {
    match v {
        Value::Number(n) => n.as_f64(),
        Value::String(s) => s.trim().parse().ok(),
        Value::Bool(b) => Some(if *b { 1.0 } else { 0.0 }),
        _ => None,
    }
}

fn compare(a: &Value, b: &Value) -> Result<std::cmp::Ordering, ExprError> {
    if let (Some(x), Some(y)) = (a.as_f64(), b.as_f64()) {
        return x
            .partial_cmp(&y)
            .ok_or_else(|| ExprError::Eval("NaN comparison".into()));
    }
    if let (Value::String(x), Value::String(y)) = (a, b) {
        return Ok(x.cmp(y));
    }
    Err(ExprError::Eval("cannot order these values".into()))
}

fn contains(hay: &Value, needle: &Value) -> bool {
    match hay {
        Value::String(s) => s.contains(&stringify(needle)),
        Value::Array(a) => a.iter().any(|e| json_eq(e, needle)),
        Value::Object(m) => match needle {
            Value::String(k) => m.contains_key(k),
            _ => false,
        },
        _ => false,
    }
}

fn add(a: &Value, b: &Value) -> Result<Value, ExprError> {
    if a.is_string() || b.is_string() {
        return Ok(Value::String(format!("{}{}", stringify(a), stringify(b))));
    }
    arith(a, b, |x, y| x + y)
}

fn arith(a: &Value, b: &Value, f: impl Fn(f64, f64) -> f64) -> Result<Value, ExprError> {
    let x = as_f64(a).ok_or_else(|| ExprError::Eval("arithmetic on non-number".into()))?;
    let y = as_f64(b).ok_or_else(|| ExprError::Eval("arithmetic on non-number".into()))?;
    let both_int = (a.is_i64() || a.is_u64()) && (b.is_i64() || b.is_u64());
    Ok(num_value(f(x, y), both_int))
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn ev(src: &str, ctx: &Value) -> Value {
        eval(src, ctx).unwrap()
    }

    #[test]
    fn literals() {
        let c = json!({});
        assert_eq!(ev("1", &c), json!(1));
        assert_eq!(ev("1.5", &c), json!(1.5));
        assert_eq!(ev("'hi'", &c), json!("hi"));
        assert_eq!(ev("\"hi\"", &c), json!("hi"));
        assert_eq!(ev("true", &c), json!(true));
        assert_eq!(ev("null", &c), json!(null));
    }

    #[test]
    fn paths() {
        let c = json!({"a": {"b": [10, 20]}, "k": "v"});
        assert_eq!(ev("a.b[1]", &c), json!(20));
        assert_eq!(ev("k", &c), json!("v"));
        assert_eq!(ev("a.missing", &c), json!(null));
        assert_eq!(ev("nope.deep.path", &c), json!(null));
    }

    #[test]
    fn comparisons_and_bools() {
        let c = json!({"n": 3, "ok": true, "s": "abc"});
        assert_eq!(ev("n == 3", &c), json!(true));
        assert_eq!(ev("n != 4", &c), json!(true));
        assert_eq!(ev("n < 5 && n > 1", &c), json!(true));
        assert_eq!(ev("n > 5 || ok", &c), json!(true));
        assert_eq!(ev("!ok", &c), json!(false));
        assert_eq!(ev("1 == 1.0", &c), json!(true));
        assert_eq!(ev("s == 'abc'", &c), json!(true));
    }

    #[test]
    fn arithmetic() {
        let c = json!({});
        assert_eq!(ev("2 + 3 * 4", &c), json!(14));
        assert_eq!(ev("(2 + 3) * 4", &c), json!(20));
        assert_eq!(ev("7 / 2", &c), json!(3.5));
        assert_eq!(ev("7 % 3", &c), json!(1));
        assert_eq!(ev("-5 + 2", &c), json!(-3));
        assert_eq!(ev("'a' + 'b'", &c), json!("ab"));
        assert_eq!(ev("'n=' + 5", &c), json!("n=5"));
    }

    #[test]
    fn contains_and_in() {
        let c = json!({"arr": [1, 2, 3], "s": "hello world", "obj": {"x": 1}});
        assert_eq!(ev("arr contains 2", &c), json!(true));
        assert_eq!(ev("arr contains 9", &c), json!(false));
        assert_eq!(ev("s contains 'world'", &c), json!(true));
        assert_eq!(ev("2 in arr", &c), json!(true));
        assert_eq!(ev("obj contains 'x'", &c), json!(true));
    }

    #[test]
    fn functions() {
        let c = json!({"s": "AbC", "arr": [1, 2], "maybe": null});
        assert_eq!(ev("len(s)", &c), json!(3));
        assert_eq!(ev("len(arr)", &c), json!(2));
        assert_eq!(ev("lower(s)", &c), json!("abc"));
        assert_eq!(ev("upper(s)", &c), json!("ABC"));
        assert_eq!(ev("default(maybe, 'fallback')", &c), json!("fallback"));
        assert_eq!(ev("default(s, 'fallback')", &c), json!("AbC"));
        assert_eq!(ev("has(s)", &c), json!(true));
        assert_eq!(ev("has(maybe)", &c), json!(false));
        assert_eq!(ev("int('42')", &c), json!(42));
        assert_eq!(ev("not(false)", &c), json!(true));
    }

    #[test]
    fn truthiness_rules() {
        let c = json!({"empty": "", "zero": 0, "arr": [], "obj": {}, "s": "x"});
        assert!(!eval_bool("empty", &c));
        assert!(!eval_bool("zero", &c));
        assert!(!eval_bool("arr", &c));
        assert!(!eval_bool("obj", &c));
        assert!(eval_bool("s", &c));
        assert!(!eval_bool("missing", &c));
    }

    #[test]
    fn eval_bool_swallows_errors() {
        let c = json!({});
        // parse error → false, not panic
        assert!(!eval_bool("1 +", &c));
        assert!(!eval_bool("@@@", &c));
    }

    #[test]
    fn div_by_zero_errors() {
        let c = json!({});
        assert!(eval("1 / 0", &c).is_err());
        assert!(eval("1 % 0", &c).is_err());
    }

    #[test]
    fn templating() {
        let c = json!({"a": {"b": "X"}, "n": 2});
        assert_eq!(render_template("v={{a.b}} n={{ n + 1 }}", &c), "v=X n=3");
        assert_eq!(render_template("no exprs here", &c), "no exprs here");
        // bad expr → empty
        assert_eq!(render_template("[{{ bad + }}]", &c), "[]");
        // legacy single-brace untouched
        assert_eq!(render_template("{key} kept", &c), "{key} kept");
    }

    #[test]
    fn realistic_edge_conditions() {
        let review_pass = json!({"output": {"passed": true, "blocking": 0}});
        assert!(eval_bool("output.passed == true", &review_pass));
        assert!(eval_bool("output.blocking == 0", &review_pass));
        let review_fail = json!({"output": {"passed": false, "blocking": 3}});
        assert!(eval_bool("output.passed == false", &review_fail));
        assert!(!eval_bool("output.blocking == 0", &review_fail));
        assert!(eval_bool("output.blocking > 0", &review_fail));
    }

    #[test]
    fn deep_nesting_is_refused_not_overflowed() {
        // 10k prefix operators / open parens used to recurse once per
        // character and abort the daemon on a workflow save.
        let bangs = format!("{}true", "!".repeat(10_000));
        let parens = format!("{}1{}", "(".repeat(10_000), ")".repeat(10_000));
        let minus = format!("{}1", "-".repeat(10_000));
        let calls = format!("{}1{}", "len(".repeat(10_000), ")".repeat(10_000));
        let index = format!("{}0{}", "a[".repeat(10_000), "]".repeat(10_000));
        for src in [&bangs, &parens, &minus, &calls, &index] {
            match validate(src) {
                Err(ExprError::Parse(m)) => {
                    assert_eq!(m, "expression nests too deeply", "{}", &src[..12])
                }
                other => panic!("expected a depth error for {}…, got {other:?}", &src[..12]),
            }
            assert!(eval(src, &json!({})).is_err());
        }
        // a long binary chain is bounded too
        let chain = format!("1{}", "+1".repeat(10_000));
        assert!(
            matches!(validate(&chain), Err(ExprError::Parse(m)) if m == "expression is too long")
        );
        // modest nesting still works
        assert!(eval_bool(&format!("{}true", "!".repeat(64)), &json!({})));
        assert_eq!(eval("((((1 + 2))))", &json!({})).unwrap(), json!(3));
    }
}

}

fn main() {
    use std::io::{self, BufRead};
    for line in io::stdin().lock().lines() {
        let line = line.unwrap();
        let cmd: Value = serde_json::from_str(&line).unwrap();
        let src = cmd.get("source").and_then(Value::as_str).unwrap_or("");
        let ctx = cmd.get("context").cloned().unwrap_or(Value::Null);
        let result = match cmd.get("op").and_then(Value::as_str).unwrap_or("eval") {
            "catalog" => json!({"value":node_catalog()}),
            "templates" => json!({"value":all_templates()}),
            "validate" => match expression::validate(src) {
                Ok(()) => json!({"value":true}), Err(e) => json!({"error":e.to_string()})
            },
            "render" => json!({"value":expression::render_template(src,&ctx)}),
            "bool" => json!({"value":expression::eval_bool(src,&ctx)}),
            _ => match expression::eval(src,&ctx) {
                Ok(v) => json!({"value":v}), Err(e) => json!({"error":e.to_string()})
            },
        };
        println!("{}",serde_json::to_string(&result).unwrap());
    }
}
