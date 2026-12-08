// Review-only exact source helpers; no original application linkage.
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
const SENSITIVE_KEYS: &[&str] = &[
    "password",
    "passwd",
    "secret",
    "client_secret",
    "api_key",
    "apikey",
    "access_token",
    "refresh_token",
    "private_key",
    "credential",
    "credentials",
    "share",
    "sharing",
    "share_with",
    "visibility",
    "permissions",
    "grant",
    "grants",
    "invite",
    "invitees",
    "collaborators",
    "acl",
];

/// Substrings in argument VALUES (URLs, paths, payloads) that mark one —
/// e.g. an API-client call to `/users/42/password` or `/repos/x/collaborators`.
const SENSITIVE_VALUE_MARKERS: &[&str] = &[
    "password",
    "credential",
    "/share",
    "/sharing",
    "/permissions",
    "/collaborators",
    "/invitations",
    "/invite",
    "/api-keys",
    "/api_keys",
    "/apikeys",
    "/tokens",
    "/oauth",
    "/members",
    "/grants",
    "/acl",
    "keychain",
];

fn key_is_sensitive(key: &str) -> bool {
    let k = key.to_ascii_lowercase();
    // Pagination cursors are not credentials (`page_token`, `next_token`).
    if k.contains("page") || k.contains("next") || k.contains("cursor") {
        return false;
    }
    SENSITIVE_KEYS.contains(&k.as_str())
        || k.ends_with("_password")
        || k.ends_with("_secret")
        || k.ends_with("_token")
        || k.ends_with("_api_key")
}

fn find_sensitive(v: &Value) -> Option<String> {
    match v {
        Value::Object(map) => {
            for (k, val) in map {
                if key_is_sensitive(k) {
                    return Some(format!("argument `{k}`"));
                }
                if let Some(hit) = find_sensitive(val) {
                    return Some(hit);
                }
            }
            None
        }
        Value::Array(items) => items.iter().find_map(find_sensitive),
        // Only URL / path-shaped values: free text (a PR comment that says
        // "password reset bug") is not an account change.
        Value::String(s) if s.starts_with('/') || s.starts_with("http") => {
            let lower = s.to_ascii_lowercase();
            SENSITIVE_VALUE_MARKERS
                .iter()
                .find(|m| lower.contains(*m))
                .map(|m| format!("a value mentioning `{}`", m.trim_start_matches('/')))
        }
        _ => None,
    }
}


pub const ARG_STRING_CAP: usize = 1024;
/// Chars kept from EACH end (head and tail) of a truncated string value.
pub const ARG_STRING_EDGE: usize = 512;
/// Hard cap on the stored `args_json` (bytes) after per-string shaping —
/// 10k short strings would otherwise still store megabytes.
pub const ARGS_JSON_MAX_BYTES: usize = 16 * 1024;
/// Bytes of the shaped document kept at the head / tail (on char
/// boundaries) when the whole document is over [`ARGS_JSON_MAX_BYTES`]. The
/// stored marker is ≈ these + JSON escaping of the kept text.
const DOC_HEAD_BYTES: usize = 8 * 1024;
const DOC_TAIL_BYTES: usize = 4 * 1024;

/// Shape `args_json` for storage (see the module doc). The result is always
/// valid JSON: input that doesn't parse and is itself over the cap is stored
/// as a truncated JSON string. Also used for `mcp_call_log.args_redacted_json`.
pub fn cap_args_json(args_json: &str) -> String {
    fn shape(v: &mut serde_json::Value) -> bool {
        match v {
            serde_json::Value::String(s) => match truncate_str(s) {
                Some(t) => {
                    *s = t;
                    true
                }
                None => false,
            },
            serde_json::Value::Array(a) => a.iter_mut().fold(false, |acc, x| shape(x) | acc),
            serde_json::Value::Object(o) => o.values_mut().fold(false, |acc, x| shape(x) | acc),
            _ => false,
        }
    }
    // Fast path: nothing can exceed the cap in a short document.
    if args_json.len() <= ARG_STRING_CAP {
        return args_json.to_string();
    }
    let shaped = match serde_json::from_str::<serde_json::Value>(args_json) {
        Ok(mut v) => {
            if shape(&mut v) {
                serde_json::to_string(&v).unwrap_or_else(|_| args_json.to_string())
            } else {
                args_json.to_string()
            }
        }
        Err(_) => {
            let t = truncate_str(args_json).unwrap_or_else(|| args_json.to_string());
            serde_json::Value::String(t).to_string()
        }
    };
    cap_doc(shaped, args_json)
}

/// Whole-document bound: over [`ARGS_JSON_MAX_BYTES`] → a marker object with
/// the byte length and sha256 of the ORIGINAL input plus head/tail of the
/// shaped text (so both ends of a huge argument list stay readable).
fn cap_doc(shaped: String, original: &str) -> String {
    if shaped.len() <= ARGS_JSON_MAX_BYTES {
        return shaped;
    }
    let mut h = DOC_HEAD_BYTES.min(shaped.len());
    while !shaped.is_char_boundary(h) {
        h -= 1;
    }
    let mut t = shaped.len().saturating_sub(DOC_TAIL_BYTES);
    while !shaped.is_char_boundary(t) {
        t += 1;
    }
    let (head, tail) = (&shaped[..h], &shaped[t..]);
    serde_json::json!({
        "_otto_truncated": true,
        "bytes": original.len(),
        "sha256": content_digest_hex(original.as_bytes()),
        "head": head,
        "tail": tail,
    })
    .to_string()
}

/// `Some(head + marker + tail)` when `s` is over the cap, else `None`.
fn truncate_str(s: &str) -> Option<String> {
    let total = s.chars().count();
    if total <= ARG_STRING_CAP {
        return None;
    }
    let head: String = s.chars().take(ARG_STRING_EDGE).collect();
    let tail: String = s.chars().skip(total - ARG_STRING_EDGE).collect();
    Some(format!(
        "{head}…[truncated: {total} chars, sha256 {}]…{tail}",
        content_digest_hex(s.as_bytes())
    ))
}


pub fn content_digest_hex(bytes: &[u8]) -> String {
    hex::encode(Sha256::digest(bytes))
}

fn main() {
 use std::io::Read;
 let mut raw=String::new(); std::io::stdin().read_to_string(&mut raw).expect("fixture input");
 let cases: Vec<Value>=serde_json::from_str(&raw).expect("fixture JSON");
 let results:Vec<Value>=cases.into_iter().map(|case| {
  let result=match case["op"].as_str().expect("op") {
   "sensitive"=>json!(find_sensitive(&case["value"])),
   "audit"=>json!(cap_args_json(case["raw"].as_str().expect("raw"))),
   _=>panic!("fixture operation")
  }; json!({"id":case["id"],"result":result})
 }).collect();
 println!("{}",serde_json::to_string_pretty(&results).expect("fixture output"));
}
