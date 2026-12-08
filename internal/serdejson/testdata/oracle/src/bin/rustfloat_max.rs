//! Pure current Rust f64::max bits oracle. Root owns build/capture.
use serde::Deserialize;
use serde_json::json;
use std::io::{self,BufRead};
#[derive(Deserialize)]struct Req{id:String,a_bits:u64,b_bits:u64}
fn main(){for line in io::stdin().lock().lines(){let line=line.unwrap();if line.is_empty(){continue};let r:Req=serde_json::from_str(&line).unwrap();let a=f64::from_bits(r.a_bits);let b=f64::from_bits(r.b_bits);let max=a.max(b);println!("{}",json!({"id":r.id,"a_bits":r.a_bits,"b_bits":r.b_bits,"max_bits":max.to_bits(),"debug":format!("{max:?}")}));}}
