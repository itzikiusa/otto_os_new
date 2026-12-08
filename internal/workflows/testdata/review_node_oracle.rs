// Code-only exact source pure review-node oracle. Root owns Cargo/bin/build.
#![allow(dead_code)]
use std::io::{self,BufRead};
mod otto_core {pub mod text {
/// Balanced top-level `{…}` spans of `text`, in order. String literals and
/// their escapes are respected, so a `}` (or `{`) inside a JSON string does
/// not end (or open) a span. A candidate that never closes (a lone `{` in
/// prose, such as "the `if x {` guard") does not end the search: the scan
/// restarts just after its `{`, so a complete object later in the text is
/// still found. An unclosed trailing `{` with nothing balanced after it
/// yields nothing.
fn balanced_object_spans(text: &str) -> impl Iterator<Item = &str> {
    let bytes = text.as_bytes();
    let mut i = 0usize;
    std::iter::from_fn(move || loop {
        let mut depth = 0usize;
        let mut start = None;
        let mut in_str = false;
        let mut escaped = false;
        while i < bytes.len() {
            let b = bytes[i];
            i += 1;
            if in_str {
                if escaped {
                    escaped = false;
                } else if b == b'\\' {
                    escaped = true;
                } else if b == b'"' {
                    in_str = false;
                }
                continue;
            }
            match b {
                // Quotes only matter inside a candidate: prose apostrophes
                // and stray `"` before the first `{` must not swallow it.
                b'"' if start.is_some() => in_str = true,
                b'{' => {
                    if depth == 0 {
                        start = Some(i - 1);
                    }
                    depth += 1;
                }
                b'}' if depth > 0 => {
                    depth -= 1;
                    if depth == 0 {
                        // `{`/`}` are ASCII, so both ends are char boundaries.
                        return start.map(|s| &text[s..i]);
                    }
                }
                _ => {}
            }
        }
        // End of input inside an open candidate: retry from just after its
        // `{` (depth/string state reset), else there is nothing left.
        i = start? + 1;
    })
}

/// The first balanced top-level `{…}` substring of `text` (string-aware), or
/// `None`. Does not check that it parses — see [`extract_json`] for that.
pub fn find_json_object(text: &str) -> Option<&str> {
    balanced_object_spans(text).next()
}

/// Tolerantly extract a JSON value from an agent / LLM reply.
///
/// 1. The first ```` ```json ```` fenced block, when its body parses (any JSON
///    value, so a fenced array works). Wins over a bare `{` earlier in prose.
/// 2. Otherwise the first balanced `{…}` span that parses as JSON — a span
///    that does not parse (`{placeholder}` in prose) is skipped, not fatal.
/// 3. `None` for prose-only input.
pub fn extract_json(text: &str) -> Option<serde_json::Value> {
    extract_json_where(text, |_| true)
}

/// [`extract_json`], but a candidate (the fence body, then each balanced
/// span in order) counts only when `accept` returns true for its value — so a
/// `{}` in a preamble ("from the `fn x() {}` change: {…}") does not shadow
/// the object the caller actually wants.
pub fn extract_json_where(
    text: &str,
    mut accept: impl FnMut(&serde_json::Value) -> bool,
) -> Option<serde_json::Value> {
    if let Some(fence) = text.find("```json") {
        let body = &text[fence + "```json".len()..];
        if let Some(end) = body.find("```") {
            if let Ok(v) = serde_json::from_str(body[..end].trim()) {
                if accept(&v) {
                    return Some(v);
                }
            }
        }
    }
    balanced_object_spans(text)
        .filter_map(|span| serde_json::from_str(span).ok())
        .find(|v| accept(v))
}


}}
mod workflow_engine {
use serde_json::{json,Value};
use crate::otto_core;
/// Per-severity deductions (percent off 100) over the OPEN findings —
/// `scoring: { bug, warn, info }`. Defaults (20/5/5) preserve the historical
/// blocking/advisory formula.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(in crate::workflow_engine) struct ScoreWeights {
    pub(in crate::workflow_engine) bug: i64,
    pub(in crate::workflow_engine) warn: i64,
    pub(in crate::workflow_engine) info: i64,
}

impl Default for ScoreWeights {
    fn default() -> Self {
        Self {
            bug: 20,
            warn: 5,
            info: 5,
        }
    }
}

impl ScoreWeights {
    /// The node's `scoring` overrides over the defaults. A missing or
    /// non-integer weight keeps its default.
    pub(in crate::workflow_engine) fn from_params(p: &Value) -> Self {
        let d = Self::default();
        let weight = |key: &str, default: i64| -> i64 {
            p.get("scoring")
                .and_then(|s| s.get(key))
                .and_then(Value::as_i64)
                .unwrap_or(default)
        };
        Self {
            bug: weight("bug", d.bug),
            warn: weight("warn", d.warn),
            info: weight("info", d.info),
        }
    }
}

/// The review's own score: 100 minus the weighted OPEN findings, clamped to
/// 0..=100. An EMPTY diff scores 0, not 100: the formula starts at a perfect
/// 100 and subtracts findings, so "nothing was reviewed" and "reviewed,
/// spotless" would produce the same number. Only one of them earned it.
pub(in crate::workflow_engine) fn review_score(
    bugs: u64,
    warns: u64,
    infos: u64,
    w: ScoreWeights,
    no_changes: bool,
) -> i64 {
    if no_changes {
        return 0;
    }
    (100 - bugs as i64 * w.bug - warns as i64 * w.warn - infos as i64 * w.info).clamp(0, 100)
}

/// The gate's score for one target: the review's own score, averaged with
/// the goals grade when the node has goals (integer mean, rounding down).
pub(in crate::workflow_engine) fn blended_score(review: i64, goals: Option<i64>) -> i64 {
    match goals {
        Some(gs) => (review + gs) / 2,
        None => review,
    }
}

/// Whether one target's review passed, and why (not).
#[derive(Debug, Clone, PartialEq, Eq)]
pub(in crate::workflow_engine) struct ReviewVerdict {
    /// Completed (status `done`) with full reviewer coverage.
    pub(in crate::workflow_engine) complete: bool,
    pub(in crate::workflow_engine) passed: bool,
    pub(in crate::workflow_engine) reason: String,
}

/// A review must COMPLETE (status "done" with full coverage), have had
/// something to review, AND clear the threshold to pass. The reasons stay
/// distinct: an incomplete review (error / timeout / still running) and an
/// empty diff BOTH produce zero findings, so reporting either as "below
/// threshold" is nonsense — the score was never the problem.
pub(in crate::workflow_engine) fn review_verdict(
    status: &str,
    coverage_complete: bool,
    no_changes: bool,
    score: i64,
    threshold: i64,
    base: &str,
) -> ReviewVerdict {
    let complete = status == "done" && coverage_complete;
    let passed = complete && !no_changes && score >= threshold;
    let reason = if passed {
        "passed".to_string()
    } else if !complete {
        if status == "done" {
            "review coverage incomplete or summary fallback not allowed".into()
        } else {
            format!("review did not complete (status: {status})")
        }
    } else if no_changes {
        format!("empty diff vs {base} — nothing was reviewed")
    } else {
        format!("below threshold ({score} < {threshold})")
    };
    ReviewVerdict {
        complete,
        passed,
        reason,
    }
}

/// Read the goals agent's reply: `(goals_score, goals_detail)`.
///
/// The reply is searched for the object the prompt asked for — one with an
/// overall `score` or a `goals` array — so a quoted `{"name":…}` from a
/// `package.json` ahead of it can't shadow it. A reply with no such object,
/// or one without an overall score, is NOT parseable: it keeps the review
/// score (the goals can't be graded) and says so in the detail, instead of
/// silently reporting `goals: []` as if no goals were configured.
pub(in crate::workflow_engine) fn goals_from_reply(
    reply: &str,
    review_score: i64,
) -> (Option<i64>, Value) {
    let found = otto_core::text::extract_json_where(reply, |v| {
        v.get("score").and_then(Value::as_i64).is_some()
            || v.get("goals").is_some_and(Value::is_array)
    });
    match found {
        Some(v) => match v.get("score").and_then(Value::as_i64) {
            Some(gs) => (
                Some(gs.clamp(0, 100)),
                v.get("goals").cloned().unwrap_or(json!([])),
            ),
            None => {
                let mut detail = v
                    .get("goals")
                    .and_then(Value::as_array)
                    .cloned()
                    .unwrap_or_default();
                detail.push(json!({ "note": "goals eval reply had no overall score" }));
                (Some(review_score), Value::Array(detail))
            }
        },
        None => (
            Some(review_score),
            json!([{ "note": "goals eval reply not parseable" }]),
        ),
    }
}

/// Fold the per-target outputs into the step output: `(output, passed)`.
///
/// Single target: its output as is. Several: the FIRST reviewed repo's fields
/// stay mirrored at the top level (back-compat for single-repo consumers);
/// the strict union gates multi-repo runs — worst score, pass only when EVERY
/// target was reviewed and passed — with per-repo detail under `reviews[]`
/// and every reviewed reference under `repos[]`. `outs` is non-empty.
pub(in crate::workflow_engine) fn aggregate(
    outs: Vec<serde_json::Map<String, Value>>,
    n_targets: usize,
) -> (serde_json::Map<String, Value>, bool) {
    let mut out = outs.first().cloned().unwrap_or_default();
    if n_targets <= 1 {
        let passed = out.get("passed").and_then(Value::as_bool).unwrap_or(false);
        return (out, passed);
    }
    let agg_score = outs
        .iter()
        .filter_map(|o| o.get("score").and_then(Value::as_i64))
        .min()
        .unwrap_or(0);
    let agg_passed = outs.len() == n_targets
        && outs
            .iter()
            .all(|o| o.get("passed").and_then(Value::as_bool).unwrap_or(false));
    out.insert("score".into(), json!(agg_score));
    out.insert("passed".into(), json!(agg_passed));
    // EVERY reviewed reference, in the `repos[]` shape collect_pr_targets
    // consumes — without this a downstream git_pr would see only the first
    // repo mirrored at top level and never open the other entries' PRs.
    let repo_targets: Vec<Value> = outs
        .iter()
        .map(|o| {
            let mut m = serde_json::Map::new();
            for k in ["repo_id", "worktree", "base"] {
                if let Some(v) = o.get(k) {
                    m.insert(k.to_string(), v.clone());
                }
            }
            Value::Object(m)
        })
        .collect();
    out.insert("repos".into(), Value::Array(repo_targets));
    out.insert(
        "reviews".into(),
        Value::Array(outs.into_iter().map(Value::Object).collect()),
    );
    (out, agg_passed)
}


pub fn dispatch(row:&Value)->Value {
 let x=&row["data"];
 match row["op"].as_str().unwrap(){
  "weights"=>{let w=ScoreWeights::from_params(x);json!({"bug":w.bug,"warn":w.warn,"info":w.info})},
  "score"=>{let w=ScoreWeights::from_params(x);json!(review_score(x["bugs"].as_u64().unwrap(),x["warns"].as_u64().unwrap(),x["infos"].as_u64().unwrap(),w,x["no_changes"].as_bool().unwrap()))},
  "blend"=>json!(blended_score(x["review"].as_i64().unwrap(),x["goals"].as_i64())),
  "verdict"=>{let v=review_verdict(x["status"].as_str().unwrap(),x["coverage"].as_bool().unwrap(),x["no_changes"].as_bool().unwrap(),x["score"].as_i64().unwrap(),x["threshold"].as_i64().unwrap(),x["base"].as_str().unwrap());json!({"complete":v.complete,"passed":v.passed,"reason":v.reason})},
  "goals"=>{let(score,detail)=goals_from_reply(x["reply"].as_str().unwrap(),x["review"].as_i64().unwrap());json!({"score":score,"detail":detail})},
  "aggregate"=>{let outs=x["outs"].as_array().unwrap().iter().map(|v|v.as_object().unwrap().clone()).collect();let(out,passed)=aggregate(outs,x["n_targets"].as_u64().unwrap()as usize);json!({"out":out,"passed":passed})},
  _=>panic!("unknown harness operation")
 }
}
}
fn main(){for line in io::stdin().lock().lines(){let line=line.unwrap();let row:serde_json::Value=serde_json::from_str(&line).unwrap();let value=workflow_engine::dispatch(&row);println!("{}",serde_json::json!({"id":row["id"],"op":row["op"],"value":value}));}}
