//! Pure synthetic JSON fixture oracle: no network, DB, app or profile access.
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use std::{collections::BTreeMap, io::{self, BufRead}};

#[derive(Deserialize)]
struct Request { id: String, schema: String, bytes: Vec<u8> }
#[derive(Serialize, Deserialize)]
struct OnboardRootReq { password: String, display_name: Option<String> }
#[derive(Serialize, Deserialize)]
struct LoginReq { username: String, password: String }
#[derive(Serialize, Deserialize)]
struct CreateApiTokenReq { label: Option<String> }
#[derive(Serialize, Deserialize)]
struct Revision { revision: i64 }
#[derive(Serialize, Deserialize)]
struct ValueReq { value: Value }
#[derive(Serialize, Deserialize)]
struct TypedMapValue { name: String, #[serde(default)] count: u32 }
#[derive(Serialize, Deserialize)]
struct TypedMapReq { containers: BTreeMap<String, TypedMapValue> }
#[derive(Serialize, Deserialize)]
struct CostAlias { #[serde(alias="cost")] cost_usd: f64 }
#[derive(Serialize, Deserialize)]
#[serde(rename_all="snake_case")]
enum ResourceKind { Connection, McpServer, AwsAccount, K8sCluster }
#[derive(Serialize, Deserialize)]
#[serde(rename_all="snake_case")]
enum SubjectKind { User, Group }
#[derive(Serialize, Deserialize)]
#[serde(rename_all="snake_case")]
enum RuleEffect { Allow, Deny }
#[derive(Serialize, Deserialize)]
#[serde(rename_all="snake_case")]
enum AccessMode { Legacy, Enforced }
#[derive(Serialize, Deserialize)]
struct AccessRule {
    id: String, subject_kind: SubjectKind, subject_id: String, effect: RuleEffect,
    operations: Vec<String>, children: Option<Vec<String>>, grantable_operations: Vec<String>,
    #[serde(default, skip_serializing_if="Option::is_none")]
    credential_connection_id: Option<String>,
}
#[derive(Serialize, Deserialize)]
struct AccessPolicy {
    kind: ResourceKind, resource_id: String, mode: AccessMode, revision: i64,
    rules: Vec<AccessRule>,
}
// Exact standalone wire declarations copied from otto-dbviewer multirun.
// Id is the source core alias; no app/database/runtime dependencies are linked.
type Id = String;
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum VarType {
    /// A quoted string literal (escaped when `escape` is on). The default.
    #[default]
    String,
    /// A numeric literal, validated — a non-number is refused.
    Number,
    /// Spliced verbatim (identifiers, lists, expressions). Caller-controlled.
    Raw,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ClusterMode {
    /// Detect the cluster and inject `ON CLUSTER` into DDL when there is one.
    #[default]
    Auto,
    /// Never inject.
    Off,
    /// Inject `ON CLUSTER <cluster_name>` (the user's override).
    Custom,
}

/// One target: a connection, optionally scoped to a database / schema /
/// Redis keyspace (`node`, same semantics as `QueryRequest.node`).
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct MultiRunTarget {
    pub connection_id: Id,
    #[serde(default)]
    pub node: Option<String>,
    /// ClickHouse only; ignored elsewhere.
    #[serde(default)]
    pub cluster_mode: ClusterMode,
    /// Required when `cluster_mode` is `custom`.
    #[serde(default)]
    pub cluster_name: Option<String>,
}

fn yes() -> bool {
    true
}

/// A placeholder and the values it takes. One value = a fixed variable; more
/// = a sweep (one run per value, combined across parameters as a cartesian
/// product, and with every target).
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MultiRunParam {
    pub name: String,
    pub values: Vec<String>,
    #[serde(default, rename = "type")]
    pub var_type: VarType,
    /// Escape quotes/backslashes inside a `string` value (default on).
    #[serde(default = "yes")]
    pub escape: bool,
}

/// What to run and where — the body of `POST /db/multi-run/plan`, and the
/// core of a start request.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MultiRunSpec {
    /// The script template (placeholders allowed).
    pub statement: String,
    pub targets: Vec<MultiRunTarget>,
    #[serde(default)]
    pub params: Vec<MultiRunParam>,
    /// Per-run row cap (default [`DEFAULT_RUN_ROWS`], clamped to [`MAX_RUN_ROWS`]).
    #[serde(default)]
    pub max_rows: Option<usize>,
    /// Per-statement timeout in ms (as `QueryRequest.timeout_ms`).
    #[serde(default)]
    pub timeout_ms: Option<u64>,
    /// Redact result cells server-side (as `QueryRequest.mask`).
    #[serde(default)]
    pub mask: Option<bool>,
    /// Refuse any write/DDL and run in the engine's native read-only mode (as
    /// `QueryRequest.read_only`) — what an agent-driven multi-run sets.
    #[serde(default)]
    pub read_only: bool,
}

/// Body of `POST /db/multi-runs`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct StartMultiRunReq {
    #[serde(flatten)]
    pub spec: MultiRunSpec,
    /// Parallel runs (1 = sequential, the default; max [`MAX_CONCURRENCY`]).
    #[serde(default)]
    pub concurrency: Option<usize>,
    /// Stop dispatching after the first failed run (default true). Runs
    /// already in flight finish; the rest are `skipped`.
    #[serde(default = "yes")]
    pub stop_on_error: bool,
    /// Explicit acknowledgement of the writes/DDL on guarded (production /
    /// read-only) targets, after the UI's typed confirmation listing every
    /// target and final statement. Without it a plan with any such run is
    /// refused up front (409 `write_blocked:`) — nothing runs.
    #[serde(default)]
    pub confirm_write: bool,
    /// The `plan_hash` of the preview the user approved. When set and the
    /// re-computed plan differs (a cluster changed, a connection was edited),
    /// the start is refused with 409 so nothing unreviewed runs.
    #[serde(default)]
    pub plan_hash: Option<String>,
}


fn category(e: &serde_json::Error)->&'static str {
    match e.classify() {
        serde_json::error::Category::Data => "data",
        serde_json::error::Category::Syntax => "syntax",
        serde_json::error::Category::Eof => "eof",
        serde_json::error::Category::Io => "io",
    }
}
fn decode<T: DeserializeOwned+Serialize>(bytes:&[u8])->Value {
    let mut de=serde_json::Deserializer::from_slice(bytes);
    match serde_path_to_error::deserialize::<_,T>(&mut de) {
        Err(e)=>json!({"category":category(e.inner()),"error":e.to_string(),"path":e.path().to_string(),"line":e.inner().line(),"column":e.inner().column()}),
        Ok(value)=>match de.end() {
            Ok(())=>json!({"category":"ok","value":value}),
            Err(e)=>json!({"category":category(&e),"error":e.to_string(),"path":"","line":e.line(),"column":e.column()}),
        },
    }
}
fn plain<T: DeserializeOwned+Serialize>(bytes:&[u8])->Value {
    match serde_json::from_slice::<T>(bytes) {
        Ok(value)=>json!({"category":"ok","value":value}),
        Err(e)=>json!({"category":category(&e),"error":e.to_string(),"path":"","line":e.line(),"column":e.column()}),
    }
}
fn main(){
    for line in io::stdin().lock().lines(){
        let line=line.expect("read synthetic fixture");
        let req:Request=serde_json::from_str(&line).expect("valid oracle envelope");
        let result=match req.schema.as_str(){
            "OnboardRootReq"=>decode::<OnboardRootReq>(&req.bytes),
            "LoginReq"=>decode::<LoginReq>(&req.bytes),
            "CreateApiTokenReq"=>decode::<CreateApiTokenReq>(&req.bytes),
            "Revision"=>decode::<Revision>(&req.bytes),
            "ValueReq"=>decode::<ValueReq>(&req.bytes),
            "TypedMapReq"=>decode::<TypedMapReq>(&req.bytes),
            "TypedMapRoot"=>decode::<BTreeMap<String,TypedMapValue>>(&req.bytes),
            "CostAlias"=>decode::<CostAlias>(&req.bytes),
            "CostAliasPlain"=>plain::<CostAlias>(&req.bytes),
            "f64"=>plain::<f64>(&req.bytes),
            "AccessPolicy"=>decode::<AccessPolicy>(&req.bytes),
            "MultiRunSpec"=>decode::<MultiRunSpec>(&req.bytes),
            "StartMultiRunReq"=>decode::<StartMultiRunReq>(&req.bytes),
            "MultiRunSpecPlain"=>plain::<MultiRunSpec>(&req.bytes),
            "StartMultiRunReqPlain"=>plain::<StartMultiRunReq>(&req.bytes),
            "ResourceKind"=>plain::<ResourceKind>(&req.bytes),
            "StringMap"=>plain::<BTreeMap<String,String>>(&req.bytes),
            "u8"=>plain::<u8>(&req.bytes),
            "u32"=>plain::<u32>(&req.bytes),
            "u64"=>plain::<u64>(&req.bytes),
            "usize"=>plain::<usize>(&req.bytes),
            _=>panic!("unknown synthetic fixture schema"),
        };
        println!("{}",json!({"id":req.id,"schema":req.schema,"result":result}));
    }
}
