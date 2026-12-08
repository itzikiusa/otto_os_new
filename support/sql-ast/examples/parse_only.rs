//! Synthetic intrinsic upstream parser memory probe. No visitor, serde, IPC or
//! policy. Counts are printed only after the AST is actually materialized.
use sqlparser::{dialect::GenericDialect, parser::Parser};
fn main() {
    let bytes = std::env::args()
        .nth(1)
        .expect("synthetic byte count")
        .parse::<usize>()
        .expect("byte count");
    let kind = std::env::args()
        .nth(2)
        .unwrap_or_else(|| "projection".into());
    let sql = if kind == "literal" {
        format!("SELECT '{}'", "x".repeat(bytes.saturating_sub(9)))
    } else if kind == "projection" {
        format!(
            "SELECT {}",
            vec!["1"; (bytes.saturating_sub(7) + 1) / 2].join(",")
        )
    } else {
        panic!("unsupported synthetic shape")
    };
    let statements = Parser::parse_sql(&GenericDialect {}, &sql).expect("synthetic SQL parse");
    println!("sql_bytes={} statements={}", sql.len(), statements.len());
    std::hint::black_box(&statements);
    std::thread::sleep(std::time::Duration::from_millis(100));
}
