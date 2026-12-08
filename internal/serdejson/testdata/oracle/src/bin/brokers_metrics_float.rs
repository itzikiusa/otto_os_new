//! Source brokers parse_prometheus numeric operation; no Otto/native deps.
use serde::Deserialize;
use serde_json::json;
use std::io::{self,BufRead};
#[derive(Deserialize)]struct Req{id:String,token:String}
fn main(){for line in io::stdin().lock().lines(){let line=line.unwrap();if line.is_empty(){continue};let r:Req=serde_json::from_str(&line).unwrap();let v=match r.token.as_str(){"NaN"|"+Inf"|"-Inf"=>json!({"id":r.id,"retained":false,"reason":"source_explicit_skip"}),_=>match r.token.parse::<f64>(){Ok(f)=>json!({"id":r.id,"retained":true,"debug":format!("{f:?}"),"value":f,"max_zero":f.max(0.0),"max_zero_debug":format!("{:?}",f.max(0.0)),"clamp":f.clamp(0.0,100000.0),"clamp_debug":format!("{:?}",f.clamp(0.0,100000.0))}),Err(e)=>json!({"id":r.id,"retained":false,"reason":e.to_string()})}};println!("{}",v)}}
