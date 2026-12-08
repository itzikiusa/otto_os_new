//! Synthetic paths only. One request per process gives each environment/CWD
//! a fresh source ProtectedSet cache. No app engine, listing or file reads.
use serde::Deserialize;
use serde_json::json;
use std::io::{self, Read};
use std::path::Path;

#[path = "/Users/otto-dev/claude_ade/crates/otto-core/src/secret_paths.rs"]
mod source;
const SOURCE_SHA256: &str = "7466286b020d05d2d4ed7ce5ca487e2d12c4b8f7576ecf94c6eeaaa05690c8e0";

#[derive(Deserialize)]
struct Env {
    home: Option<String>,
    data_dir: Option<String>,
    log_dir: Option<String>,
}
#[derive(Deserialize)]
struct Identity {
    metadata_path: String,
    candidate_path: String,
}
#[derive(Deserialize)]
struct Input {
    name: String,
    cwd: Option<String>,
    env: Env,
    paths: Vec<String>,
    #[serde(default)]
    identities: Vec<Identity>,
}
fn set_env(name: &str, value: Option<&String>) {
    if let Some(value) = value { std::env::set_var(name, value); }
    else { std::env::remove_var(name); }
}
fn main() {
    let mut raw = String::new();
    io::stdin().read_to_string(&mut raw).expect("synthetic stdin");
    let input: Input = serde_json::from_str(&raw).expect("one synthetic request per process");
    if let Some(cwd) = &input.cwd {
        std::env::set_current_dir(cwd).expect("owned fixture cwd");
    }
    // Never inherit a user's real HOME/data/log policy accidentally.
    set_env("HOME", input.env.home.as_ref());
    set_env("OTTO_DATA_DIR", input.env.data_dir.as_ref());
    set_env("OTTO_LOG_DIR", input.env.log_dir.as_ref());
    let set = source::protected_set();
    let results: Vec<_> = input.paths.iter().map(|raw| {
        let path = Path::new(raw);
        json!({
            "path": raw,
            "strip_firmlink": source::strip_firmlink(path),
            "canonicalize_prospective": source::canonicalize_prospective(path),
            "is_denied_file": source::is_denied_file(path),
            "is_denied_dir": source::is_denied_dir(path),
            "in_protected_dir": set.in_protected_dir(path),
            "contains_protected_dir": set.contained_in(path),
            "subtree_root_denial": source::subtree_root_denial(path)
        })
    }).collect();
    let identities: Vec<_> = input.identities.iter().map(|item| {
        let id = std::fs::metadata(&item.metadata_path).ok()
            .and_then(|metadata| source::metadata_id(&metadata));
        json!({
            "metadata_path": item.metadata_path,
            "candidate_path": item.candidate_path,
            "has_metadata_identity": id.is_some(),
            "is_protected_dir": set.is_protected_dir(Path::new(&item.candidate_path), id)
        })
    }).collect();
    println!("{}", serde_json::to_string_pretty(&json!({
        "name": input.name,
        "source_sha256": SOURCE_SHA256,
        "home_dir": source::home_dir(),
        "otto_data_dirs": source::otto_data_dirs(),
        "results": results,
        "identities": identities
    })).expect("oracle output"));
}
