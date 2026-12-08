// Differential test oracle ONLY: no production process, daemon, network or proxy.
// Exact source helper extractions/provenance: grpc/testdata/json-oracle-provenance.json.
use std::io::{self,BufRead};
use prost::Message as _;
use prost_reflect::{DescriptorPool, DynamicMessage, Kind, MessageDescriptor};
use serde_json::{json,Value};
use serde::Serialize as _;
static PROTO_COMPILES: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
mod source_error {
//! Unified error type. otto-server maps each variant to an HTTP status.

/// Workspace-wide error enum; crates converge their failures into this type.
#[derive(Debug, thiserror::Error)]
pub enum Error {
    /// Entity does not exist (HTTP 404).
    #[error("not found: {0}")]
    NotFound(String),
    /// Missing or invalid credentials (HTTP 401).
    #[error("unauthorized")]
    Unauthorized,
    /// Authenticated but not allowed (HTTP 403).
    #[error("forbidden: {0}")]
    Forbidden(String),
    /// State conflict, e.g. duplicate username (HTTP 409).
    #[error("conflict: {0}")]
    Conflict(String),
    /// Invalid input (HTTP 400).
    #[error("invalid: {0}")]
    Invalid(String),
    /// Payload exceeds an allowed size cap (HTTP 413). e.g. a proof media blob
    /// over `proof::MEDIA_CAP`.
    #[error("payload too large: {0}")]
    PayloadTooLarge(String),
    /// Unsupported media / content type (HTTP 415). e.g. a proof media blob whose
    /// MIME is not in the allow-list.
    #[error("unsupported media type: {0}")]
    UnsupportedMedia(String),
    /// Upstream dependency failed: git provider, CLI, network (HTTP 502).
    #[error("upstream: {0}")]
    Upstream(String),
    /// Unexpected internal failure (HTTP 500).
    #[error("internal: {0}")]
    Internal(String),
}

/// Convenience result alias used across all crates.
pub type Result<T> = std::result::Result<T, Error>;

impl Error {
    /// Stable machine-readable code used in API problem responses.
    pub fn code(&self) -> &'static str {
        match self {
            Error::NotFound(_) => "not_found",
            Error::Unauthorized => "unauthorized",
            Error::Forbidden(_) => "forbidden",
            Error::Conflict(_) => "conflict",
            Error::Invalid(_) => "invalid",
            Error::PayloadTooLarge(_) => "payload_too_large",
            Error::UnsupportedMedia(_) => "unsupported_media_type",
            Error::Upstream(_) => "upstream",
            Error::Internal(_) => "internal",
        }
    }
}

impl From<serde_json::Error> for Error {
    fn from(e: serde_json::Error) -> Self {
        Error::Invalid(format!("json: {e}"))
    }
}

}
use source_error::Error;

fn invalid(msg: impl Into<String>) -> Error {
    Error::Invalid(msg.into())
}

fn upstream(msg: impl Into<String>) -> Error {
    Error::Upstream(msg.into())
}

fn pool_from_proto(proto: &str) -> Result<DescriptorPool, Error> {
    if proto.trim().is_empty() {
        return Err(invalid("empty .proto"));
    }
    PROTO_COMPILES.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
    let dir = tempfile::tempdir().map_err(|e| upstream(e.to_string()))?;
    let proto_path = dir.path().join("service.proto");
    std::fs::write(&proto_path, proto).map_err(|e| upstream(e.to_string()))?;
    let fds = protox::compile([&proto_path], [dir.path()])
        .map_err(|e| invalid(format!("proto parse error: {e}")))?;
    // Round-trip through bytes so prost-types version identity never matters.
    let mut buf = Vec::new();
    fds.encode(&mut buf)
        .map_err(|e| upstream(format!("encode descriptors: {e}")))?;
    DescriptorPool::decode(buf.as_slice())
        .map_err(|e| invalid(format!("descriptor build error: {e}")))
}

fn json_skeleton(msg: &MessageDescriptor, depth: u8) -> String {
    serde_json::to_string_pretty(&skeleton_value(msg, depth)).unwrap_or_else(|_| "{}".to_string())
}

fn skeleton_value(msg: &MessageDescriptor, depth: u8) -> Value {
    let mut map = serde_json::Map::new();
    for field in msg.fields() {
        map.insert(
            field.json_name().to_string(),
            field_placeholder(&field, depth),
        );
    }
    Value::Object(map)
}

fn field_placeholder(field: &prost_reflect::FieldDescriptor, depth: u8) -> Value {
    if field.is_list() {
        return Value::Array(Vec::new());
    }
    if field.is_map() {
        return Value::Object(serde_json::Map::new());
    }
    match field.kind() {
        Kind::Double
        | Kind::Float
        | Kind::Int32
        | Kind::Int64
        | Kind::Uint32
        | Kind::Uint64
        | Kind::Sint32
        | Kind::Sint64
        | Kind::Fixed32
        | Kind::Fixed64
        | Kind::Sfixed32
        | Kind::Sfixed64 => json!(0),
        Kind::Bool => json!(false),
        Kind::String | Kind::Bytes => json!(""),
        Kind::Enum(_) => json!(0),
        Kind::Message(m) => {
            if depth >= 3 {
                Value::Object(serde_json::Map::new())
            } else {
                skeleton_value(&m, depth + 1)
            }
        }
    }
}

fn dynamic_to_value(msg: &DynamicMessage) -> Value {
    serde_json::to_value(msg).unwrap_or(Value::Null)
}

fn dynamic_to_json(msg: &DynamicMessage) -> String {
    let mut buf = Vec::new();
    let mut ser = serde_json::Serializer::pretty(&mut buf);
    match msg.serialize(&mut ser) {
        Ok(_) => String::from_utf8(buf).unwrap_or_else(|_| "{}".to_string()),
        Err(e) => json!({ "error": format!("serialize response: {e}") }).to_string(),
    }
}
fn main() {
 let path=std::env::args().nth(1).expect("explicit private oracle .proto path");
 let source=std::fs::read_to_string(path).expect("oracle source");
 let pool=pool_from_proto(&source).expect("oracle compile");
 let desc=pool.get_message_by_name("oracle.Message").expect("oracle.Message");
 for line in io::stdin().lock().lines(){
  let line=line.expect("input line");if line.trim().is_empty(){continue}
  let row:Value=serde_json::from_str(&line).expect("JSONL envelope");
  let id=row.get("id").cloned().unwrap_or(Value::Null);
  if let Some(raw_bytes)=row.get("wire_bytes").and_then(Value::as_array){
   // Source DynDecoder::decode at grpc.rs411-413 calls this exact official
   // DynamicMessage decoder; no tonic/server build or alternate wire parser.
   let bytes:Vec<u8>=raw_bytes.iter().map(|n|u8::try_from(n.as_u64().expect("wire byte integer")).expect("wire byte range")).collect();
   match DynamicMessage::decode(desc.clone(),bytes.as_slice()){
    Err(e)=>println!("{}",json!({"id":id,"mode":"wire","accepted":false,"stage":"protobuf-wire","error":e.to_string()})),
    Ok(message)=>println!("{}",json!({"id":id,"mode":"wire","accepted":true,"pretty":dynamic_to_json(&message),"value_json":dynamic_to_value(&message).to_string()})),
   }
   continue;
  }
  let raw=row["body"].as_str().expect("raw lexical body string");
  for mode in ["raw","host-no-vars"] {
   // Source routes::grpc::substitute_message, with an empty vars map: parse
   // serde_json::Value BEFORE dynamic protobuf decode; visit changes no text.
   let body=if mode=="host-no-vars" {
    match serde_json::from_str::<Value>(if raw.trim().is_empty(){"{}"}else{raw}){
     Ok(value)=>value.to_string(),
     Err(e)=>{println!("{}",json!({"id":id,"mode":mode,"accepted":false,"stage":"host-json","error":format!("invalid: Invalid gRPC message JSON: {e}")}));continue}
    }
   }else{if raw.trim().is_empty(){"{}".to_string()}else{raw.to_string()}};
   let mut de=serde_json::Deserializer::from_str(&body);
   match DynamicMessage::deserialize(desc.clone(),&mut de){
    Err(e)=>println!("{}",json!({"id":id,"mode":mode,"accepted":false,"stage":"protobuf-json","effective_body":body,"error":format!("invalid: request JSON does not match message: {e}")})),
    Ok(message)=>{
     let bytes=message.encode_to_vec();
     // Echo instrumentation is not source JSON acceptance: protobuf's wire
     // recursion cap can reject a deeply nested JSON-accepted message.
     let roundtrip=DynamicMessage::decode(desc.clone(),bytes.as_slice());
     let (roundtrip_pretty,wire_roundtrip_error)=match roundtrip{
      Ok(decoded)=>(Some(dynamic_to_json(&decoded)),None),
      Err(error)=>(None,Some(error.to_string())),
     };
     // Strings retain float/u64 lexemes and source JSON ordering; the outer
     // oracle envelope must not normalize either through a generic JSON value.
     let mut output=json!({"id":id,"mode":mode,"accepted":true,"effective_body":body,"pretty":dynamic_to_json(&message),"value_json":dynamic_to_value(&message).to_string(),"roundtrip_pretty":roundtrip_pretty,"skeleton":json_skeleton(&desc,0),"wire_bytes":bytes,"end_error_not_used_for_acceptance":de.end().err().map(|e|e.to_string())});
     if let Some(error)=wire_roundtrip_error{output["wire_roundtrip_error"]=Value::String(error)}
     println!("{output}");
    }
   }
  }
 }
}
