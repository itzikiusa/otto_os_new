//! Test-only oracle: compile the pinned read-only source emulator in isolation.
use std::io::{self, BufRead};
use serde_json::{json, Value};
use unicode_width::UnicodeWidthChar;

fn hex(bytes: &[u8]) -> String { bytes.iter().map(|b| format!("{b:02x}")).collect() }
fn decode_hex(value: &str) -> Vec<u8> {
 assert_eq!(value.len()%2,0);
 (0..value.len()).step_by(2).map(|i|u8::from_str_radix(&value[i..i+2],16).unwrap()).collect()
}
fn number(v: &Value, key: &str) -> u16 { v[key].as_u64().unwrap().try_into().unwrap() }
fn snapshot(screen: &vt100::Screen, take: usize) -> Vec<u8> {
 let mut out = if take == 0 { Vec::new() } else { screen.scrollback_rows_formatted(take) };
 if !out.is_empty() { for _ in 1..screen.size().0 { out.extend_from_slice(b"\r\n"); } }
 out.extend_from_slice(b"\x1b[2J\x1b[H"); out.extend_from_slice(&screen.state_formatted()); out
}
fn main() {
 if std::env::args().any(|arg|arg=="--width-ranges") {
  let width=|cp:u32|char::from_u32(cp).map(|c|c.width().unwrap_or(1)).unwrap_or(1);
  let mut ranges=Vec::new();let mut start=0u32;let mut current=width(0);
  for cp in 1..=0x110000u32 {
   let next=if cp==0x110000 { usize::MAX } else { width(cp) };
   if next!=current {ranges.push(json!([start,cp-1,current]));start=cp;current=next;}
  }
  println!("{}",json!(ranges));return;
 }

 for line in io::stdin().lock().lines() {
  let line=line.unwrap();if line.trim().is_empty(){continue;}
  let case:Value=serde_json::from_str(&line).unwrap();
  let mut parser=vt100::Parser::new(number(&case,"rows"),number(&case,"cols"),case["history"].as_u64().unwrap() as usize);
  for step in case["steps"].as_array().unwrap(){match step["op"].as_str().unwrap(){
   "feed"=>parser.process(&decode_hex(step["hex"].as_str().unwrap())),
   "resize"=>parser.screen_mut().set_size(number(step,"rows"),number(step,"cols")),
   "cap"=>parser.screen_mut().set_scrollback_len(step["lines"].as_u64().unwrap() as usize),
   other=>panic!("unknown operation {other}"),
  }}
  let screen=parser.screen();let (rows,cols)=screen.size();let (r,c)=screen.cursor_position();let (hist,cells)=screen.scrollback_stats();
  let take=case["take"].as_u64().unwrap() as usize;
  let expect=json!({"size":[rows,cols],"cursor":[r,c],"contents":screen.contents(),"rows":screen.rows(0,cols).collect::<Vec<_>>(),"wrapped":(0..rows).map(|r|screen.row_wrapped(r)).collect::<Vec<_>>(),"state_hex":hex(&screen.state_formatted()),"contents_hex":hex(&screen.contents_formatted()),"history_hex":hex(&screen.scrollback_rows_formatted(take)),"history_stats":[hist,cells],"cap":screen.scrollback_len(),"modes_hex":hex(&screen.input_mode_formatted()),"attrs_hex":hex(&screen.attributes_formatted()),"snapshot_hex":hex(&snapshot(screen,take))});
  println!("{}",json!({"case":case,"expect":expect}));
 }
}
