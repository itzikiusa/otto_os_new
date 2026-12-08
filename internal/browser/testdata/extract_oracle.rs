//! Code-only differential harness. Not linked into Otto; root owns execution.
#[path="source_extract.rs"] mod extract;
#[path="source_select.rs"] mod select;
use std::io::{self,BufRead};
use serde_json::{json,Value};
fn main(){
 for line in io::stdin().lock().lines(){
  let line=line.expect("fixture stdin");let v:Value=serde_json::from_str(&line).expect("fixture JSON");
  let html=v.get("html").and_then(Value::as_str).expect("html string");
  let readable=extract::readability(html);
  let mut out=json!({"id":v.get("id"),"title":select::extract_title(html),"readability":readable,"markdown":extract::html_to_markdown(&readable),"direct_markdown":extract::html_to_markdown(html)});
  if let Some(selector)=v.get("selector").and_then(Value::as_str){match select::select_capped(html,selector){Ok(matches)=>{out["matches"]=json!(matches);},Err(e)=>{out["query_error"]=json!(e.to_string());}}}
  println!("{}",serde_json::to_string(&out).expect("fixture serialization"));
 }
}
