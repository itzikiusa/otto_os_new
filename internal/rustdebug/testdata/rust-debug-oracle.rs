// Review-only std oracle for source service.rs canonical_string object keys.
// No application crate, network, profile or credential is read. Coordinator runs.
fn json_string(text: &str) -> String {
    let mut out = String::from("\"");
    for c in text.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}
fn main() {
    let mut ranges = Vec::new();
    let mut start = None;
    for scalar in 0..=0x10ffffu32 {
        let escaped = match char::from_u32(scalar) {
            None => false,
            Some(c) => {
                let text = c.to_string();
                let debug = format!("{text:?}");
                let raw = format!("\"{text}\"");
                let unicode_escape = format!("\"\\u{{{scalar:x}}}\"");
                let special = matches!(c, '\0' | '\t' | '\r' | '\n' | '\\' | '"');
                assert!(special || debug == raw || debug == unicode_escape, "unclassified Rust Debug scalar {scalar:x}: {debug}");
                debug == unicode_escape
            }
        };
        if escaped && start.is_none() { start = Some(scalar); }
        if !escaped {
            if let Some(first) = start.take() { ranges.push((first, scalar - 1)); }
        }
    }
    if let Some(first) = start { ranges.push((first, 0x10ffff)); }
    print!("{{\"unicode_escape_ranges\":[");
    for (index, (first,last)) in ranges.iter().enumerate() {
        if index > 0 { print!(","); }
        print!("[{first},{last}]");
    }
    print!("],\"fixtures\":{{");
    let fixtures = ["plain", "nul\0", "\u{1b}\u{7f}", "\t\n\r", "quote\"slash\\single'", "<>&", "é", "e\u{301}", "\u{00a0}\u{00ad}", "\u{200d}\u{2060}\u{feff}", "\u{2028}\u{2029}", "🦀\u{fe0f}"];
    for (index,text) in fixtures.iter().enumerate() {
        if index > 0 { print!(","); }
        print!("{}:{}", json_string(text), json_string(&format!("{text:?}")));
    }
    println!("}}}}");
}
