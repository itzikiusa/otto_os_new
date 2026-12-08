//! Fixture-only protocol tests. They launch only the private parser binary;
//! no database driver, listener, user files, or original Otto daemon is used.
use serde_json::{json, Value};
use std::io::{Read, Write};
use std::process::{Command, Stdio};

fn request(mut value: Value) -> Value {
    value["protocol"] = json!(2);
    let mut child = Command::new(env!("CARGO_BIN_EXE_otto-sql-ast"))
        .env_clear()
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .expect("start parser fixture");
    let body = value
        .as_object_mut()
        .unwrap()
        .remove("sql")
        .map(|v| v.as_str().unwrap().as_bytes().to_vec());
    let payload = serde_json::to_vec(&value).unwrap();
    let mut input = child.stdin.take().unwrap();
    input
        .write_all(&(payload.len() as u32).to_be_bytes())
        .unwrap();
    input.write_all(&payload).unwrap();
    if let Some(body) = body {
        for chunk in body.chunks(64 * 1024) {
            input
                .write_all(&(chunk.len() as u32).to_be_bytes())
                .unwrap();
            input.write_all(chunk).unwrap()
        }
        input.write_all(&0u32.to_be_bytes()).unwrap()
    };
    drop(input);
    let mut output = child.stdout.take().unwrap();
    let mut header = [0; 4];
    output.read_exact(&mut header).unwrap();
    let length = u32::from_be_bytes(header) as usize;
    assert!(length <= 64 * 1024);
    let mut control = vec![0; length];
    output.read_exact(&mut control).unwrap();
    let control: Value = serde_json::from_slice(&control).unwrap();
    assert_eq!(control["protocol"], 2);
    assert_eq!(control["id"], value["id"]);
    let mut body = Vec::new();
    loop {
        output.read_exact(&mut header).unwrap();
        let length = u32::from_be_bytes(header) as usize;
        if length == 0 {
            break;
        };
        assert!(length <= 64 * 1024);
        let offset = body.len();
        body.resize(offset + length, 0);
        output.read_exact(&mut body[offset..]).unwrap()
    }
    let body: Value = serde_json::from_slice(&body).unwrap();
    let mut response = serde_json::Map::new();
    response.insert("protocol".into(), json!(2));
    response.insert("id".into(), value["id"].clone());
    response.insert(control["status"].as_str().unwrap().into(), body);
    assert!(child.wait().unwrap().success());
    Value::Object(response)
}

#[test]
fn exact_parser_version_and_four_dialects() {
    let hello = request(json!({"protocol":1,"id":1,"op":"hello"}));
    assert_eq!(hello["result"]["parser_version"], "0.63.0");
    for dialect in ["mysql", "postgres", "generic", "clickhouse"] {
        let response =
            request(json!({"protocol":1,"id":2,"op":"parse","dialect":dialect,"sql":"SELECT 1"}));
        assert!(response["error"].is_null(), "{response}");
        assert_eq!(
            response["result"]["statements"].as_array().unwrap().len(),
            1
        );
        assert!(response["result"]["statements"][0]["Query"].is_object());
    }
}

#[test]
fn lexer_error_preserves_prefix_and_raw_filename_mode() {
    let response = request(
        json!({"protocol":1,"id":3,"op":"tokenize","dialect":"mysql","sql":"LOAD DATA LOCAL INFILE 'file\\n' 'unterminated","options":{"unescape":false,"retain_partial":true}}),
    );
    let result = &response["result"];
    assert!(result["lex_error"]["message"]
        .as_str()
        .unwrap()
        .contains("Unterminated"));
    assert!(result["tokens"]
        .as_array()
        .unwrap()
        .iter()
        .any(|t| t["token"]["SingleQuotedString"] == "file\\n"));
}

#[test]
fn full_ast_keeps_nested_write_and_exact_number_lexeme() {
    let response = request(
        json!({"protocol":1,"id":4,"op":"parse","dialect":"postgres","sql":"WITH gone AS (DELETE FROM orders RETURNING *) SELECT 18446744073709551615 FROM gone"}),
    );
    assert!(response["error"].is_null(), "{response}");
    let ast = response["result"]["statements"].to_string();
    assert!(ast.contains("Delete"));
    assert!(ast.contains("18446744073709551615"));
    let events = response["result"]["visit"].as_array().unwrap();
    assert!(events
        .iter()
        .any(|e| e["hook"] == "query" && e["phase"] == "pre"));
    assert!(events
        .iter()
        .any(|e| e["hook"] == "relation" && e["display"] == "orders"));
}

#[test]
fn invalid_sql_is_not_an_empty_success() {
    let response = request(
        json!({"protocol":1,"id":5,"op":"parse","dialect":"postgres","sql":"SELECT 'unterminated"}),
    );
    assert_eq!(response["error"]["kind"], "syntax");
    assert!(response["error"]["message"]
        .as_str()
        .unwrap()
        .starts_with("sql parser error:"));
    assert!(response.get("result").is_none());
    let empty = request(
        json!({"protocol":1,"id":6,"op":"parse","dialect":"postgres","sql":"-- comment only"}),
    );
    assert_eq!(empty["result"]["statements"].as_array().unwrap().len(), 0);
}

#[test]
fn unrelated_control_fields_are_protocol_failure() {
    let response = request(json!({"protocol":2,"id":7,"op":"hello","dialect":"mysql"}));
    assert_eq!(response["error"]["kind"], "protocol");
    assert!(response.get("result").is_none());
}
