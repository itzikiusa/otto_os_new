// Pure std-only path semantics oracle. Inputs are synthetic TSV strings; this
// never canonicalizes, lists, opens or writes any supplied path.
use std::io::{self, BufRead};
use std::path::Path;
fn hex(s: &str) -> String { s.as_bytes().iter().map(|b| format!("{b:02x}")).collect() }
fn main() {
    for line in io::stdin().lock().lines() {
        let line = line.expect("stdin");
        let v: Vec<_> = line.split('\t').collect();
        let result = match v.as_slice() {
            ["join", left, right] => hex(&Path::new(left).join(right).to_string_lossy()),
            ["parent", left, _] => Path::new(left).parent().map(|p| hex(&p.to_string_lossy())).unwrap_or_else(|| "NONE".to_string()),
            ["prefix", left, right] => Path::new(left).starts_with(right).to_string(),
            ["eq", left, right] => (Path::new(left) == Path::new(right)).to_string(),
            _ => panic!("invalid synthetic case"),
        };
        println!("{result}");
    }
}
