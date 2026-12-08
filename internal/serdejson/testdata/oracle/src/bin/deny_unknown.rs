//! Pure source DTO acceptance/error fixture; no original app is linked.
use serde::{Deserialize,Serialize,de::DeserializeOwned};
use serde_json::{Value,json};
use std::io::{self,BufRead};
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UiControlReq {
    pub enabled: bool,
}


#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Risk {
    Read,
    Navigate,
    LocalWrite,
    Outward,
}


#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UiCommandSpec {
    pub name: String,
    pub module: String,
    pub route: String,
    pub risk: Risk,
    pub timeout_ms: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub headless: Option<String>,
    pub description: String,
    pub input_schema: Value,
    /// Block marker / note — ignored.
    #[serde(default, rename = "$comment", skip_serializing_if = "Option::is_none")]
    pub comment: Option<String>,
}


#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
struct CatalogFile {
    #[serde(default, rename = "$comment")]
    _comment: Option<String>,
    version: u32,
    commands: Vec<UiCommandSpec>,
}

#[derive(Deserialize)]
struct Request{id:String,schema:String,bytes:Vec<u8>}
fn category(e:&serde_json::Error)->&'static str{match e.classify(){serde_json::error::Category::Data=>"data",serde_json::error::Category::Syntax=>"syntax",serde_json::error::Category::Eof=>"eof",serde_json::error::Category::Io=>"io"}}
fn decode<T:DeserializeOwned>(raw:&[u8],path:bool)->Value{
 if !path{return match serde_json::from_slice::<T>(raw){Ok(_)=>json!({"category":"ok"}),Err(e)=>json!({"category":category(&e),"error":e.to_string(),"path":"","line":e.line(),"column":e.column()})};}
 let mut de=serde_json::Deserializer::from_slice(raw);
 match serde_path_to_error::deserialize::<_,T>(&mut de){Err(e)=>json!({"category":category(e.inner()),"error":e.to_string(),"path":e.path().to_string(),"line":e.inner().line(),"column":e.inner().column()}),Ok(_)=>match de.end(){Ok(())=>json!({"category":"ok"}),Err(e)=>json!({"category":category(&e),"error":e.to_string(),"path":"","line":e.line(),"column":e.column()})}}
}
fn main(){for line in io::stdin().lock().lines(){let req:Request=serde_json::from_str(&line.expect("read synthetic fixture")).expect("valid fixture envelope");let result=match req.schema.as_str(){"UiControlReq"=>decode::<UiControlReq>(&req.bytes,true),"CatalogFile"=>decode::<CatalogFile>(&req.bytes,false),"UiCommandSpec"=>decode::<UiCommandSpec>(&req.bytes,false),_=>panic!("unknown schema")};println!("{}",json!({"id":req.id,"schema":req.schema,"result":result}));}}
