//! Exact source wire types; synthetic input only, no application/runtime dependencies.
use serde::{Deserialize,Serialize,de::DeserializeOwned};
use serde_json::{Value,json};
use std::io::{self,BufRead};
type Id=String;
#[derive(Deserialize)]
struct Request{id:String,schema:String,bytes:Vec<u8>}
// ---------------------------------------------------------------------------
// Orchestrator
// ---------------------------------------------------------------------------

/// `POST /api/v1/workspaces/{id}/orchestrate`
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OrchestrateReq {
    pub text: String,
    #[serde(default)]
    pub optimize: bool,
    #[serde(default)]
    pub ai_fallback: bool,
    /// Session that currently has focus in the UI (fallback target).
    pub focused_session_id: Option<Id>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OrchestrateResp {
    pub plan: ActionPlan,
    /// The optimized prompt, when `optimize` was requested.
    pub optimized_text: Option<String>,
}

/// `POST /api/v1/workspaces/{id}/orchestrate/execute`
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExecutePlanReq {
    pub plan: ActionPlan,
}

pub type ActionPlan = Vec<Action>;

/// A single orchestrator action, produced by parsing plain English.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
#[serde(tag = "action", rename_all = "snake_case")]
pub enum Action {
    /// Spawn `count` agent sessions of `provider`.
    SpawnSessions { provider: String, count: u8 },
    /// Send `text` to every running agent session in the workspace.
    Broadcast { text: String },
    /// Open a saved connection as a new session.
    OpenConnection { connection_id: Id },
    /// Send `text` to one specific session.
    RunCommand { session_id: Id, text: String },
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
  let req:Request=serde_json::from_str(&line.expect("synthetic fixture line")).expect("fixture envelope");
  let result=match req.schema.as_str(){
   "Action"=>decode::<Action>(&req.bytes),"ActionPlain"=>plain::<Action>(&req.bytes),
   "ActionPlan"=>decode::<ActionPlan>(&req.bytes),"ActionPlanPlain"=>plain::<ActionPlan>(&req.bytes),
   "OrchestrateReq"=>decode::<OrchestrateReq>(&req.bytes),"OrchestrateReqPlain"=>plain::<OrchestrateReq>(&req.bytes),
   "ExecutePlanReq"=>decode::<ExecutePlanReq>(&req.bytes),"ExecutePlanReqPlain"=>plain::<ExecutePlanReq>(&req.bytes),
   _=>panic!("unknown fixture schema")
  };
  println!("{}",json!({"id":req.id,"schema":req.schema,"result":result}));
 }
}
