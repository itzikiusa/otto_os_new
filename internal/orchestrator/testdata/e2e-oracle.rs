//! Pure original-source E2E response capture. Never linked into the Go runtime.
//! Reads synthetic prompts only; artifact publishers are not invoked.
#[path = "/Users/otto-dev/claude_ade/crates/otto-orchestrator/src/e2e_stub.rs"]
mod source;
use std::io::{self,BufRead};
fn main(){
 for line in io::stdin().lock().lines(){
  let request:serde_json::Value=serde_json::from_str(&line.expect("fixture line")).expect("fixture JSON");
  let prompt=request["prompt"].as_str().expect("synthetic prompt");
  println!("{}",serde_json::json!({"id":request["id"],"prompt":prompt,"reply":source::canned_reply(prompt)}));
 }
}
