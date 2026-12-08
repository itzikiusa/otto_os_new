//! Upstream-only i32/u16 source diagnostics. Root owns execution and provenance.
use serde::{Deserialize,Serialize,de::DeserializeOwned};
use serde_json::{json,Value};
use std::io::{self,BufRead};
#[derive(Deserialize)] struct Request {id:String,schema:String,bytes:Vec<u8>}
#[derive(Deserialize,Serialize)] struct I32Req {value:i32}
#[derive(Deserialize,Serialize)] struct U16Req {value:u16}
fn run<T:DeserializeOwned+Serialize>(r:&Request)->Value{
 let mut de=serde_json::Deserializer::from_slice(&r.bytes);
 match serde_path_to_error::deserialize::<_,T>(&mut de){
  Ok(v)=>match de.end(){Ok(())=>json!({"id":r.id,"ok":true,"value":v}),Err(e)=>json!({"id":r.id,"ok":false,"error":e.to_string(),"message":e.to_string(),"path":".","line":e.line(),"column":e.column()})},
  Err(e)=>{let path=e.path().to_string();let rendered=e.to_string();let e=e.inner();json!({"id":r.id,"ok":false,"error":rendered,"message":e.to_string(),"path":path,"line":e.line(),"column":e.column()})}
 }
}
fn main(){for line in io::stdin().lock().lines(){let line=line.unwrap();if line.is_empty(){continue};let r:Request=serde_json::from_str(&line).unwrap();let v=match r.schema.as_str(){"i32"=>run::<i32>(&r),"u16"=>run::<u16>(&r),"I32Req"=>run::<I32Req>(&r),"U16Req"=>run::<U16Req>(&r),_=>panic!("unknown fixture schema")};println!("{}",serde_json::to_string(&v).unwrap());}}
