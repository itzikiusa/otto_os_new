//! Synthetic-input oracle; includes the frozen source parser, never its engine.
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::io::{self, Read};

mod types {
    use super::*;
    #[derive(Clone, Debug, Serialize, Deserialize)]
    pub struct Heading {
        pub level: u8,
        pub text: String,
        pub line: u32,
    }
    #[derive(Clone, Debug, Serialize, Deserialize)]
    pub struct OutgoingLink {
        pub raw_target: String,
        pub dst_path: Option<String>,
        pub kind: String,
        pub anchor: Option<String>,
        pub alias: Option<String>,
    }
}

#[path = "/Users/otto-dev/claude_ade/crates/otto-vault/src/parse.rs"]
mod source_parse;

#[derive(Deserialize)]
struct Input {
    name: String,
    content: String,
}

fn main() {
    let mut input = String::new();
    io::stdin().read_to_string(&mut input).expect("fixture stdin");
    let fixtures: Vec<Input> = serde_json::from_str(&input).expect("synthetic fixture array");
    let output: Vec<_> = fixtures.into_iter().map(|fixture| {
        let note = source_parse::parse_note(&fixture.content);
        json!({"name":fixture.name,"parsed":{
            "title":note.title,"okf_type":note.okf_type,"description":note.description,
            "frontmatter":note.frontmatter,"has_frontmatter":note.has_frontmatter,
            "parse_error":note.parse_error,"tags":note.tags,"aliases":note.aliases,
            "headings":note.headings,"links":note.links,"word_count":note.word_count
        }})
    }).collect();
    println!("{}", serde_json::to_string_pretty(&output).expect("fixture output"));
}
