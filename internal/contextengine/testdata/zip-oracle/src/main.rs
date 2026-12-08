//! Pure synthetic-byte oracle. No library/profile filesystem writes.
//! Source context::Library::import_zip uses these exact two zip APIs.
use std::io::{self, BufRead, Cursor, Read};
use serde_json::{json, Value};

fn unhex(text: &str) -> Vec<u8> {
    text.as_bytes().chunks_exact(2).map(|pair| {
        u8::from_str_radix(std::str::from_utf8(pair).unwrap(), 16).unwrap()
    }).collect()
}
fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}
fn run(input: Value) -> Value {
    let bytes = unhex(input["hex"].as_str().unwrap());
    let mut archive = match zip::ZipArchive::new(Cursor::new(bytes)) {
        Ok(archive) => archive,
        Err(error) => return json!({"id":input["id"],"accepted":false,"error":error.to_string()}),
    };
    let mut files = Vec::new();
    for index in 0..archive.len() {
        match archive.by_index(index) {
            Ok(mut file) => {
                let name = file.name().unwrap().to_string();
                let enclosed = file.enclosed_name().map(|path| path.to_string_lossy().replace('\\', "/"));
                let mut body = Vec::new();
                let read_error = file.read_to_end(&mut body).err().map(|error| error.to_string());
                files.push(json!({"name":name,"enclosed":enclosed,"is_dir":file.is_dir(),"body_hex":hex(&body),"read_error":read_error}));
            }
            Err(error) => files.push(json!({"entry_error":error.to_string()})),
        }
    }
    json!({"id":input["id"],"accepted":true,"files":files})
}
fn main() {
    for line in io::stdin().lock().lines() {
        let input: Value = serde_json::from_str(&line.unwrap()).unwrap();
        println!("{}", run(input));
    }
}
