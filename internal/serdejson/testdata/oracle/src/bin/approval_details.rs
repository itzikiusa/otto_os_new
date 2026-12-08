// Review-only exact-source approval-detail oracle; no application linkage.
// Extraction byte ranges and hashes: approval_details.provenance.json.
use serde_json::{json, Value};
pub fn i64_lenient(v: &Value) -> Option<i64> {
    v.as_i64()
        .or_else(|| v.as_str().and_then(|s| s.trim().parse().ok()))
}

pub fn dangerous_detail(tool: &str, args: &Value) -> String {
    let short = tool.strip_prefix("otto.").unwrap_or(tool);
    match short {
        "create_scheduled_task" | "update_scheduled_task" => {
            let name = args.get("name").and_then(Value::as_str).unwrap_or("(unnamed)");
            let sched = args.get("schedule");
            let cadence = sched
                .and_then(|s| s.get("cadence"))
                .and_then(Value::as_str)
                .unwrap_or("interval");
            let cad = match sched.and_then(|s| s.get("every_min")).and_then(i64_lenient) {
                Some(m) => format!("{cadence} (every {m} min)"),
                None => cadence.to_string(),
            };
            let dest = args
                .get("destination")
                .and_then(|d| d.get("type"))
                .and_then(Value::as_str)
                .unwrap_or("none");
            let prompt: String = args
                .get("prompt")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(160)
                .collect();
            format!(
                "Recurring agent job '{name}' — cadence: {cad}; destination: {dest}; prompt: {prompt}"
            )
        }
        // Surface the concrete target of each new outward-facing / mutating tool so
        // the approver knows exactly what capability they are granting.
        "run_workflow" => format!(
            "Run workflow '{}'",
            args.get("workflow_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "cancel_workflow_run" => format!(
            "Cancel workflow run '{}'",
            args.get("run_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "query_db" => {
            let stmt: String = args
                .get("statement")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(400)
                .collect();
            format!(
                "Run a database statement that may write, on connection '{}'{}: {stmt}",
                args.get("connection_id").and_then(Value::as_str).unwrap_or("?"),
                args.get("node")
                    .and_then(Value::as_str)
                    .map(|n| format!(" ({n})"))
                    .unwrap_or_default()
            )
        }
        "produce_broker_message" => format!(
            "Produce a message to topic '{}' on cluster '{}'",
            args.get("topic").and_then(Value::as_str).unwrap_or("?"),
            args.get("cluster_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "create_pr" => format!(
            "Open a PR on repo '{}': {} ({} → {})",
            args.get("repo_id").and_then(Value::as_str).unwrap_or("?"),
            args.get("title").and_then(Value::as_str).unwrap_or(""),
            args.get("source_branch").and_then(Value::as_str).unwrap_or("?"),
            args.get("target_branch").and_then(Value::as_str).unwrap_or("?")
        ),
        "comment_pr" => format!(
            "Comment on PR #{} of repo '{}'",
            args.get("number").and_then(i64_lenient).unwrap_or(0),
            args.get("repo_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "merge_pr" => format!(
            "MERGE PR #{} of repo '{}' (strategy: {}{})",
            args.get("number").and_then(i64_lenient).unwrap_or(0),
            args.get("repo_id").and_then(Value::as_str).unwrap_or("?"),
            args.get("strategy")
                .and_then(Value::as_str)
                .unwrap_or("provider default"),
            if args
                .get("delete_source_branch")
                .and_then(Value::as_bool)
                .unwrap_or(false)
            {
                ", deleting the source branch"
            } else {
                ""
            }
        ),
        "start_pr_review" => format!(
            "Start a multi-agent review of PR #{} on repo '{}'",
            args.get("pr_number").and_then(i64_lenient).unwrap_or(0),
            args.get("repo_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "create_issue" => format!(
            "Create a {} in project '{}': \"{}\"",
            args.get("issue_type").and_then(Value::as_str).unwrap_or("?"),
            args.get("project_key").and_then(Value::as_str).unwrap_or("?"),
            args.get("summary").and_then(Value::as_str).unwrap_or("?")
        ),
        "comment_issue" => format!(
            "Comment on issue '{}'",
            args.get("key").and_then(Value::as_str).unwrap_or("?")
        ),
        "transition_issue" => format!(
            "Transition issue '{}' (transition '{}')",
            args.get("key").and_then(Value::as_str).unwrap_or("?"),
            args.get("transition_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "api_execute" => format!(
            "API request '{}' executed against environment '{}' (confirm={}, confirm_new_host={}) in workspace '{}'",
            args.get("request_id").and_then(Value::as_str).unwrap_or("?"),
            args.get("environment_id").and_then(Value::as_str).unwrap_or("active"),
            args.get("confirm").and_then(Value::as_bool).unwrap_or(false),
            args.get("confirm_new_host").and_then(Value::as_bool).unwrap_or(false),
            args.get("workspace_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "api_upsert_request" => format!(
            "Save API request '{}' ({} {}) in workspace '{}'",
            args.get("name").and_then(Value::as_str).unwrap_or("?"),
            args.get("method")
                .and_then(Value::as_str)
                .unwrap_or("?")
                .to_ascii_uppercase(),
            args.get("url").and_then(Value::as_str).unwrap_or("?"),
            args.get("workspace_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "api_run_automation" => format!(
            "Run API automation '{}' in workspace '{}'",
            args.get("automation_id").and_then(Value::as_str).unwrap_or("?"),
            args.get("workspace_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "post_swarm_board" => format!(
            "Post to swarm '{}' board",
            args.get("swarm_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "assistant_remember" => {
            let text: String = args
                .get("text")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(160)
                .collect();
            format!("Remember about you (Otto Assistant memory): {text}")
        }
        "assistant_forget" => format!(
            "Forget your Otto Assistant memories matching '{}'",
            args.get("query").and_then(Value::as_str).unwrap_or("?")
        ),
        "test_integration" => format!(
            "Send a test message to the '{}' channel of a workspace",
            args.get("channel").and_then(Value::as_str).unwrap_or("?")
        ),
        "broadcast_message" => {
            let text: String = args
                .get("text")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(120)
                .collect();
            format!("Broadcast a message to live agent sessions: {text}")
        }
        "open_session" => format!(
            "Open a new '{}' agent session in workspace '{}' and hand it an opening prompt",
            args.get("provider").and_then(Value::as_str).unwrap_or("?"),
            args.get("workspace_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "send_message" => {
            let text: String = args
                .get("text")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(120)
                .collect();
            format!(
                "Send a message to agent session '{}': {text}",
                args.get("session_id").and_then(Value::as_str).unwrap_or("?")
            )
        }
        "run_self_improvement" => format!(
            "Run a self-improvement pass on workspace '{}'",
            args.get("workspace_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "approve_improvement_edit" => format!(
            "Apply self-improvement edit '{}' (mutates skills/config)",
            args.get("edit_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "reject_improvement_edit" => format!(
            "Reject self-improvement edit '{}'",
            args.get("edit_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "rollback_improvement_edit" => format!(
            "Roll back applied self-improvement edit '{}'",
            args.get("edit_id").and_then(Value::as_str).unwrap_or("?")
        ),
        // AWS / Kubernetes console writers: show the approver the exact target.
        "aws_athena_query" => {
            let sql: String = args
                .get("sql")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(200)
                .collect();
            format!(
                "Run an Athena query (billed per byte scanned) on AWS account '{}' (database '{}', workgroup '{}'): {sql}",
                args.get("account_id").and_then(Value::as_str).unwrap_or("?"),
                args.get("database").and_then(Value::as_str).unwrap_or("-"),
                args.get("workgroup").and_then(Value::as_str).unwrap_or("-")
            )
        }
        "aws_sqs_send" => format!(
            "Send a message to SQS queue '{}' on AWS account '{}'",
            args.get("url").and_then(Value::as_str).unwrap_or("?"),
            args.get("account_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "aws_sqs_peek" => format!(
            "Peek messages on SQS queue '{}' on AWS account '{}' (increments their receive count; can dead-letter)",
            args.get("url").and_then(Value::as_str).unwrap_or("?"),
            args.get("account_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "k8s_pod_http" => format!(
            "HTTP {} {} on port {} of {} in namespace '{}' of cluster '{}'",
            args.get("method").and_then(Value::as_str).unwrap_or("?"),
            args.get("path").and_then(Value::as_str).unwrap_or("?"),
            args.get("port")
                .map(|p| p.to_string())
                .unwrap_or_else(|| "?".into()),
            match (args.get("pod").and_then(Value::as_str), args.get("workload")) {
                (Some(p), _) => format!("pod {p}"),
                (None, Some(w)) => format!(
                    "every pod of {}/{}",
                    w.get("kind").and_then(Value::as_str).unwrap_or("?"),
                    w.get("name").and_then(Value::as_str).unwrap_or("?")
                ),
                _ => "?".into(),
            },
            args.get("namespace").and_then(Value::as_str).unwrap_or("?"),
            args.get("cluster_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "k8s_action" => format!(
            "Kubernetes action '{}' on {}/{} in namespace '{}' of cluster '{}'",
            args.get("action").and_then(Value::as_str).unwrap_or("?"),
            args.get("kind").and_then(Value::as_str).unwrap_or("?"),
            args.get("name").and_then(Value::as_str).unwrap_or("?"),
            args.get("namespace").and_then(Value::as_str).unwrap_or("?"),
            args.get("cluster_id").and_then(Value::as_str).unwrap_or("?")
        ),
        "design_assist" => {
            let prompt: String = args
                .get("prompt")
                .and_then(Value::as_str)
                .unwrap_or("")
                .chars()
                .take(160)
                .collect();
            format!(
                "Start a design agent turn ({}) on design artifact '{}' — it spawns an agent session and commits a new version: {prompt}",
                args.get("mode").and_then(Value::as_str).unwrap_or("refine"),
                args.get("artifact_id").and_then(Value::as_str).unwrap_or("?")
            )
        }
        "design_link" => format!(
            "Link design artifact '{}' {} {} '{}'",
            args.get("artifact_id").and_then(Value::as_str).unwrap_or("?"),
            args.get("rel").and_then(Value::as_str).unwrap_or("?"),
            args.get("dst_kind").and_then(Value::as_str).unwrap_or("?"),
            args.get("dst_id").and_then(Value::as_str).unwrap_or("?")
        ),
        _ => format!("External agent requests the dangerous tool '{tool}'."),
    }
}

fn main() {
    use std::io::Read;
    let mut input=String::new();
    std::io::stdin().read_to_string(&mut input).expect("input");
    let cases:Vec<Value>=serde_json::from_str(&input).expect("case vector JSON");
    let output:Vec<Value>=cases.into_iter().map(|case| {
        let tool=case["tool"].as_str().expect("tool");
        json!({"id":case["id"],"tool":tool,"args":case["args"],"result":dangerous_detail(tool,&case["args"])})
    }).collect();
    println!("{}",serde_json::to_string_pretty(&output).expect("output"));
}
