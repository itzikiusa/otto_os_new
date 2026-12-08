//! Narrow upstream dependency adapter: persistent SQL/regex protocol plus an
//! explicitly selected fresh API-script child. No Otto daemon crates are linked.
mod apiclient_script;
mod browser_html;
use serde::ser::SerializeMap;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use sqlparser::ast::{self, Expr, ObjectName, Query, Statement, TableFactor, Visit, Visitor};
use sqlparser::dialect::{
    ClickHouseDialect, Dialect, GenericDialect, MySqlDialect, PostgreSqlDialect,
};
use sqlparser::parser::Parser;
use sqlparser::tokenizer::Tokenizer;
use std::io::{self, Read, Write};
use std::ops::ControlFlow;

const CHUNK_BYTES: usize = 64 * 1024;
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Options {
    unescape: bool,
    retain_partial: bool,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Request {
    protocol: u32,
    id: u64,
    op: String,
    dialect: Option<String>,
    options: Option<Options>,
    category: Option<String>,
    style: Option<String>,
    pattern: Option<String>,
}
#[derive(Serialize)]
struct Failure {
    kind: &'static str,
    message: String,
}
fn failure(kind: &'static str, message: impl Into<String>) -> Failure {
    Failure {
        kind,
        message: message.into(),
    }
}
fn dialect(name: &str) -> Result<Box<dyn Dialect>, Failure> {
    match name {
        "mysql" => Ok(Box::new(MySqlDialect {})),
        "postgres" => Ok(Box::new(PostgreSqlDialect {})),
        "generic" => Ok(Box::new(GenericDialect {})),
        "clickhouse" => Ok(Box::new(ClickHouseDialect {})),
        _ => Err(failure("protocol", "unsupported dialect")),
    }
}

// A compact syntax shape for the recursive read-proof consumer. This records
// variants/fields only: all decisions about reads/rights remain in Go.
fn query_shape(query: &Query) -> Value {
    json!({"body":body_shape(&query.body),"with":query.with.as_ref().map(|w|w.cte_tables.iter().map(|c|query_shape(&c.query)).collect::<Vec<_>>())})
}
fn body_shape(body: &ast::SetExpr) -> Value {
    use ast::SetExpr;
    match body {
        SetExpr::Select(s) => json!({"kind":"Select","into":s.into.is_some()}),
        SetExpr::Query(q) => json!({"kind":"Query","query":query_shape(q)}),
        SetExpr::SetOperation { left, right, .. } => {
            json!({"kind":"SetOperation","left":body_shape(left),"right":body_shape(right)})
        }
        SetExpr::Values(_) => json!({"kind":"Values"}),
        SetExpr::Insert(_) => json!({"kind":"Insert"}),
        SetExpr::Update(_) => json!({"kind":"Update"}),
        SetExpr::Delete(_) => json!({"kind":"Delete"}),
        SetExpr::Merge(_) => json!({"kind":"Merge"}),
        SetExpr::Table(_) => json!({"kind":"Table"}),
    }
}
#[derive(Default)]
struct ArgumentValues(Vec<Value>);
impl Visitor for ArgumentValues {
    type Break = ();
    fn pre_visit_expr(&mut self, expr: &Expr) -> ControlFlow<()> {
        if let Expr::Value(v) = expr {
            self.0
                .push(serde_json::to_value(v).expect("serialize upstream value"));
        }
        ControlFlow::Continue(())
    }
}
fn argument_values<T: Visit>(args: &T) -> Vec<Value> {
    let mut values = ArgumentValues::default();
    let _ = args.visit(&mut values);
    values.0
}
#[derive(Serialize)]
struct Event {
    phase: &'static str,
    hook: &'static str,
    id: u64,
    parent: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    display: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    payload: Option<Value>,
}
#[derive(Default)]
struct Events {
    records: Vec<Event>,
    stack: Vec<u64>,
    next: u64,
}
impl Events {
    fn pre(&mut self, hook: &'static str, display: Option<String>, payload: Option<Value>) {
        self.next += 1;
        let id = self.next;
        self.records.push(Event {
            phase: "pre",
            hook,
            id,
            parent: self.stack.last().copied(),
            display,
            payload,
        });
        self.stack.push(id);
    }
    fn post(&mut self, hook: &'static str) {
        let id = self.stack.pop().expect("paired upstream visitor");
        self.records.push(Event {
            phase: "post",
            hook,
            id,
            parent: self.stack.last().copied(),
            display: None,
            payload: None,
        });
    }
}
impl Visitor for Events {
    type Break = ();
    fn pre_visit_query(&mut self, q: &Query) -> ControlFlow<()> {
        self.pre("query", None, Some(query_shape(q)));
        ControlFlow::Continue(())
    }
    fn post_visit_query(&mut self, _: &Query) -> ControlFlow<()> {
        self.post("query");
        ControlFlow::Continue(())
    }
    fn pre_visit_statement(&mut self, s: &Statement) -> ControlFlow<()> {
        let payload = match s {
            Statement::Query(q) => json!({"kind":"Query","query":query_shape(q)}),
            Statement::ExplainTable { .. } => json!({"kind":"ExplainTable"}),
            Statement::Explain {
                analyze,
                statement,
                options,
                ..
            } => {
                json!({"kind":"Explain","analyze":analyze,"options":options,"statement_kind":if matches!(statement.as_ref(),Statement::Query(_)){"Query"}else{"Other"},"query":match statement.as_ref(){Statement::Query(q)=>Some(query_shape(q)),_=>None}})
            }
            Statement::Insert(_) => json!({"kind":"Insert"}),
            Statement::Update(_) => json!({"kind":"Update"}),
            Statement::Delete(_) => json!({"kind":"Delete"}),
            Statement::Truncate(_) => json!({"kind":"Truncate"}),
            Statement::CreateTable(_) => json!({"kind":"CreateTable"}),
            Statement::AlterTable(_) => json!({"kind":"AlterTable"}),
            Statement::CreateIndex(_) => json!({"kind":"CreateIndex"}),
            Statement::Drop { .. } => json!({"kind":"Drop"}),
            _ => json!({"kind":"Other"}),
        };
        self.pre("statement", None, Some(payload));
        ControlFlow::Continue(())
    }
    fn post_visit_statement(&mut self, _: &Statement) -> ControlFlow<()> {
        self.post("statement");
        ControlFlow::Continue(())
    }
    fn pre_visit_expr(&mut self, e: &Expr) -> ControlFlow<()> {
        let payload = match e {
            Expr::Function(f) => {
                json!({"kind":"Function","name":f.name.to_string(),"argument_values":argument_values(&f.args)})
            }
            Expr::Cast { data_type, .. } => {
                json!({"kind":"Cast","data_type":data_type.to_string()})
            }
            Expr::TypedString(v) => {
                json!({"kind":"TypedString","data_type":v.data_type.to_string()})
            }
            _ => json!({"kind":"Other"}),
        };
        self.pre("expr", None, Some(payload));
        ControlFlow::Continue(())
    }
    fn post_visit_expr(&mut self, _: &Expr) -> ControlFlow<()> {
        self.post("expr");
        ControlFlow::Continue(())
    }
    fn pre_visit_table_factor(&mut self, t: &TableFactor) -> ControlFlow<()> {
        let payload = match t {
            TableFactor::Table { name, args, .. } => {
                json!({"kind":"Table","name":name.to_string(),"has_args":args.is_some(),"argument_values":args.as_ref().map(argument_values).unwrap_or_default()})
            }
            TableFactor::Function { name, args, .. } => {
                json!({"kind":"Function","name":name.to_string(),"argument_values":argument_values(args)})
            }
            TableFactor::Derived { .. } => json!({"kind":"Derived"}),
            TableFactor::NestedJoin { .. } => json!({"kind":"NestedJoin"}),
            _ => json!({"kind":"Other"}),
        };
        self.pre("table_factor", None, Some(payload));
        ControlFlow::Continue(())
    }
    fn post_visit_table_factor(&mut self, _: &TableFactor) -> ControlFlow<()> {
        self.post("table_factor");
        ControlFlow::Continue(())
    }
    fn pre_visit_relation(&mut self, n: &ObjectName) -> ControlFlow<()> {
        self.pre("relation", Some(n.to_string()), None);
        ControlFlow::Continue(())
    }
    fn post_visit_relation(&mut self, _: &ObjectName) -> ControlFlow<()> {
        self.post("relation");
        ControlFlow::Continue(())
    }
    fn pre_visit_select(&mut self, _: &ast::Select) -> ControlFlow<()> {
        self.pre("select", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_select(&mut self, _: &ast::Select) -> ControlFlow<()> {
        self.post("select");
        ControlFlow::Continue(())
    }
    fn pre_visit_value(&mut self, _: &ast::ValueWithSpan) -> ControlFlow<()> {
        self.pre("value", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_value(&mut self, _: &ast::ValueWithSpan) -> ControlFlow<()> {
        self.post("value");
        ControlFlow::Continue(())
    }
    fn pre_visit_ident(&mut self, _: &ast::Ident) -> ControlFlow<()> {
        self.pre("ident", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_ident(&mut self, _: &ast::Ident) -> ControlFlow<()> {
        self.post("ident");
        ControlFlow::Continue(())
    }
    fn pre_visit_order_by(&mut self, _: &ast::OrderBy) -> ControlFlow<()> {
        self.pre("order_by", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_order_by(&mut self, _: &ast::OrderBy) -> ControlFlow<()> {
        self.post("order_by");
        ControlFlow::Continue(())
    }
    fn pre_visit_order_by_expr(&mut self, _: &ast::OrderByExpr) -> ControlFlow<()> {
        self.pre("order_by_expr", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_order_by_expr(&mut self, _: &ast::OrderByExpr) -> ControlFlow<()> {
        self.post("order_by_expr");
        ControlFlow::Continue(())
    }
    fn pre_visit_group_by(&mut self, _: &ast::GroupByExpr) -> ControlFlow<()> {
        self.pre("group_by", None, None);
        ControlFlow::Continue(())
    }
    fn post_visit_group_by(&mut self, _: &ast::GroupByExpr) -> ControlFlow<()> {
        self.post("group_by");
        ControlFlow::Continue(())
    }
}
#[derive(Serialize)]
struct LexedToken {
    token: sqlparser::tokenizer::Token,
    span: sqlparser::tokenizer::Span,
    display: String,
}
fn format_node<T: serde::de::DeserializeOwned + std::fmt::Display + std::fmt::Debug>(
    node: &[u8],
    style: &str,
) -> Result<String, Failure> {
    let mut deserializer = serde_json::Deserializer::from_slice(node);
    // Source formats typed ASTs directly. Remove only this extra JSON depth
    // bound; the SQL parser's original recursion protection remains enabled.
    deserializer.disable_recursion_limit();
    let v =
        T::deserialize(&mut deserializer).map_err(|_| failure("protocol", "invalid AST node"))?;
    deserializer
        .end()
        .map_err(|_| failure("protocol", "trailing AST node data"))?;
    Ok(if style == "debug" {
        format!("{v:?}")
    } else {
        v.to_string()
    })
}
enum ResultBody {
    Hello,
    Closed,
    Parsed {
        statements: Vec<Statement>,
        visit: Vec<Event>,
    },
    Lexed {
        tokens: Vec<LexedToken>,
        lex_error: Option<Failure>,
    },
    Formatted(String),
    HTML(Value),
    RegexMatch {
        matched: Option<bool>,
        error: Option<&'static str>,
    },
}
impl Serialize for ResultBody {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let mut map = serializer.serialize_map(None)?;
        match self {
            Self::Hello => {
                map.serialize_entry("parser_version", "0.63.0")?;
                map.serialize_entry("dialects", &["mysql", "postgres", "generic", "clickhouse"])?;
            }
            Self::Closed => map.serialize_entry("closed", &true)?,
            Self::Parsed { statements, visit } => {
                map.serialize_entry("parser_version", "0.63.0")?;
                map.serialize_entry("statements", statements)?;
                map.serialize_entry("visit", visit)?;
            }
            Self::Lexed { tokens, lex_error } => {
                map.serialize_entry("parser_version", "0.63.0")?;
                map.serialize_entry("tokens", tokens)?;
                map.serialize_entry("lex_error", lex_error)?;
            }
            Self::RegexMatch { matched, error } => {
                map.serialize_entry("regex_version", "1.13.1")?;
                map.serialize_entry("matched", matched)?;
                map.serialize_entry("error", error)?;
            }
            Self::Formatted(text) => map.serialize_entry("text", text)?,
            Self::HTML(value) => {
                let fields = value.as_object().ok_or_else(|| serde::ser::Error::custom("invalid HTML result"))?;
                for (key, value) in fields { map.serialize_entry(key, value)?; }
            },
        };
        map.end()
    }
}
struct Response {
    protocol: u32,
    id: u64,
    result: Option<ResultBody>,
    error: Option<Failure>,
}
struct ChunkWriter<'a, W: Write> {
    output: &'a mut W,
    buffer: Vec<u8>,
}
impl<'a, W: Write> ChunkWriter<'a, W> {
    fn new(output: &'a mut W) -> Self {
        Self {
            output,
            buffer: Vec::with_capacity(CHUNK_BYTES),
        }
    }
    fn flush_chunk(&mut self) -> io::Result<()> {
        if !self.buffer.is_empty() {
            self.output
                .write_all(&(self.buffer.len() as u32).to_be_bytes())?;
            self.output.write_all(&self.buffer)?;
            self.buffer.clear();
        }
        Ok(())
    }
    fn finish(mut self) -> io::Result<()> {
        self.flush_chunk()?;
        self.output.write_all(&0u32.to_be_bytes())?;
        self.output.flush()
    }
}
impl<W: Write> Write for ChunkWriter<'_, W> {
    fn write(&mut self, mut bytes: &[u8]) -> io::Result<usize> {
        let length = bytes.len();
        while !bytes.is_empty() {
            let take = (CHUNK_BYTES - self.buffer.len()).min(bytes.len());
            self.buffer.extend_from_slice(&bytes[..take]);
            bytes = &bytes[take..];
            if self.buffer.len() == CHUNK_BYTES {
                self.flush_chunk()?
            }
        }
        Ok(length)
    }
    fn flush(&mut self) -> io::Result<()> {
        self.flush_chunk()?;
        self.output.flush()
    }
}
fn read_frame(input: &mut impl Read) -> io::Result<Vec<u8>> {
    let mut header = [0; 4];
    input.read_exact(&mut header)?;
    let length = u32::from_be_bytes(header) as usize;
    if length == 0 || length > CHUNK_BYTES {
        return Err(io::Error::other("invalid control frame"));
    };
    let mut bytes = vec![0; length];
    input.read_exact(&mut bytes)?;
    Ok(bytes)
}
fn read_chunks(input: &mut impl Read) -> io::Result<Vec<u8>> {
    read_chunks_limited(input, None)
}
fn read_chunks_limited(input: &mut impl Read, maximum: Option<usize>) -> io::Result<Vec<u8>> {
    let mut bytes = Vec::new();
    loop {
        let mut header = [0; 4];
        input.read_exact(&mut header)?;
        let length = u32::from_be_bytes(header) as usize;
        if length == 0 {
            return Ok(bytes);
        };
        if length > CHUNK_BYTES {
            return Err(io::Error::other("oversize chunk"));
        };
        let start = bytes.len();
        let end = start
            .checked_add(length)
            .ok_or_else(|| io::Error::other("body length overflow"))?;
        if maximum.is_some_and(|maximum| end > maximum) {
            return Err(io::Error::other(
                "regex haystack exceeds source prefix bound",
            ));
        }
        bytes.try_reserve(length).map_err(io::Error::other)?;
        bytes.resize(end, 0);
        input.read_exact(&mut bytes[start..])?
    }
}
fn write_response(output: &mut impl Write, response: &Response) -> io::Result<()> {
    let header=serde_json::to_vec(&json!({"protocol":response.protocol,"id":response.id,"status":if response.result.is_some(){"result"}else{"error"}})).map_err(io::Error::other)?;
    output.write_all(&(header.len() as u32).to_be_bytes())?;
    output.write_all(&header)?;
    let mut chunks = ChunkWriter::new(output);
    if let Some(result) = &response.result {
        serde_json::to_writer(&mut chunks, result).map_err(io::Error::other)?
    } else if let Some(error) = &response.error {
        serde_json::to_writer(&mut chunks, error).map_err(io::Error::other)?
    } else {
        return Err(io::Error::other("missing response body"));
    };
    chunks.finish()
}
fn handle(request: &Request, body: &[u8]) -> Result<ResultBody, Failure> {
    if request.protocol != 2 || request.id == 0 {
        return Err(failure("protocol", "invalid protocol or request identity"));
    }
    match request.op.as_str() {
        "html_extract" | "html_select" | "html_check_selector" | "html_markdown" => {
            browser_html::handle(&request.op, body)
                .map(ResultBody::HTML)
                .map_err(|error| failure("protocol", error))
        },
        "regex_is_match" => {
            let haystack = std::str::from_utf8(body)
                .map_err(|_| failure("protocol", "regex haystack is not UTF-8"))?;
            if body.len() > (1 << 20) {
                return Err(failure(
                    "protocol",
                    "regex haystack exceeds source prefix bound",
                ));
            }
            let pattern = request
                .pattern
                .as_deref()
                .ok_or_else(|| failure("protocol", "missing regex pattern"))?;
            if pattern.len() > 1000 {
                return Ok(ResultBody::RegexMatch {
                    matched: None,
                    error: Some("pattern is longer than 1000 characters"),
                });
            }
            match regex::RegexBuilder::new(pattern)
                .size_limit(1 << 20)
                .build()
            {
                Ok(regex) => Ok(ResultBody::RegexMatch {
                    matched: Some(regex.is_match(haystack)),
                    error: None,
                }),
                Err(_) => Ok(ResultBody::RegexMatch {
                    matched: None,
                    error: Some("invalid regular expression"),
                }),
            }
        }
        "hello" => Ok(ResultBody::Hello),
        "close" => Ok(ResultBody::Closed),
        "parse" | "tokenize" => {
            let sql = std::str::from_utf8(body)
                .map_err(|_| failure("protocol", "SQL body is not UTF-8"))?;
            let dialect = dialect(
                request
                    .dialect
                    .as_deref()
                    .ok_or_else(|| failure("protocol", "missing dialect"))?,
            )?;
            if request.op == "parse" {
                if request.options.is_some() {
                    return Err(failure(
                        "protocol",
                        "parse does not accept tokenizer options",
                    ));
                };
                let statements = Parser::parse_sql(dialect.as_ref(), sql)
                    .map_err(|e| failure("syntax", e.to_string()))?;
                let mut events = Events::default();
                let _ = statements.visit(&mut events);
                Ok(ResultBody::Parsed {
                    statements,
                    visit: events.records,
                })
            } else {
                let options = request
                    .options
                    .as_ref()
                    .ok_or_else(|| failure("protocol", "missing tokenizer options"))?;
                let mut tokens = Vec::new();
                let error = Tokenizer::new(dialect.as_ref(), sql)
                    .with_unescape(options.unescape)
                    .tokenize_with_location_into_buf(&mut tokens)
                    .err();
                if error.is_some() && !options.retain_partial {
                    return Err(failure("tokenize", error.unwrap().to_string()));
                };
                let tokens = tokens
                    .into_iter()
                    .map(|t| LexedToken {
                        display: t.token.to_string(),
                        token: t.token,
                        span: t.span,
                    })
                    .collect::<Vec<_>>();
                Ok(ResultBody::Lexed {
                    tokens,
                    lex_error: error.map(|e| failure("tokenize", e.to_string())),
                })
            }
        }
        "format" => {
            let node = body;
            let style = request
                .style
                .as_deref()
                .ok_or_else(|| failure("protocol", "missing format style"))?;
            if style != "debug" && style != "display" {
                return Err(failure("protocol", "unsupported format style"));
            };
            let text = match request.category.as_deref() {
                Some("expr") => format_node::<Expr>(node, style),
                Some("value") => format_node::<ast::Value>(node, style),
                Some("binary_operator") => format_node::<ast::BinaryOperator>(node, style),
                Some("object_name") => format_node::<ObjectName>(node, style),
                Some("data_type") => format_node::<ast::DataType>(node, style),
                _ => Err(failure("protocol", "unsupported AST category")),
            }?;
            Ok(ResultBody::Formatted(text))
        }
        _ => Err(failure("protocol", "unsupported operation")),
    }
}
fn parse_control(payload: &[u8]) -> Result<Request, Failure> {
    let request: Request = serde_json::from_slice(payload)
        .map_err(|_| failure("protocol", "invalid request envelope"))?;
    let keys: serde_json::Map<String, Value> = serde_json::from_slice(payload)
        .map_err(|_| failure("protocol", "invalid request envelope"))?;
    let expected: &[&str] = match request.op.as_str() {
        "hello" | "close" | "html_extract" | "html_select" | "html_check_selector" | "html_markdown" => &["protocol", "id", "op"],
        "regex_is_match" => &["protocol", "id", "op", "pattern"],
        "parse" => &["protocol", "id", "op", "dialect"],
        "tokenize" => &["protocol", "id", "op", "dialect", "options"],
        "format" => &["protocol", "id", "op", "category", "style"],
        _ => return Err(failure("protocol", "unsupported operation")),
    };
    if keys.len() != expected.len() || expected.iter().any(|key| !keys.contains_key(*key)) {
        return Err(failure("protocol", "invalid operation fields"));
    };
    Ok(request)
}
fn main() {
    // The one-job branch precedes all persistent SQL protocol initialization.
    // Its Go host must use the fixed confined launcher and owns kill/reap.
    if std::env::args().nth(1).as_deref() == Some(apiclient_script::CHILD_ARG) {
        std::process::exit(if apiclient_script::run_child() { 0 } else { 1 });
    }
    std::panic::set_hook(Box::new(|_| {}));
    let mut input = io::stdin().lock();
    let mut output = io::stdout().lock();
    loop {
        let payload = match read_frame(&mut input) {
            Ok(b) => b,
            Err(_) => break,
        };
        let request = parse_control(&payload);
        #[derive(Deserialize)]
        struct Identity {
            id: u64,
        }
        let id = request.as_ref().map(|r| r.id).unwrap_or_else(|_| {
            serde_json::from_slice::<Identity>(&payload)
                .map(|identity| identity.id)
                .unwrap_or(0)
        });
        let body = if request.as_ref().is_ok_and(|r| {
            matches!(
                r.op.as_str(),
                "parse" | "tokenize" | "format" | "regex_is_match" | "html_extract" | "html_select" | "html_check_selector" | "html_markdown"
            )
        }) {
            let maximum = request
                .as_ref()
                .ok()
                .filter(|r| r.op == "regex_is_match")
                .map(|_| 1 << 20);
            let read = match maximum {
                Some(maximum) => read_chunks_limited(&mut input, Some(maximum)),
                None => read_chunks(&mut input),
            };
            match read {
                Ok(b) => b,
                Err(_) => break,
            }
        } else {
            Vec::new()
        };
        let close = request.as_ref().is_ok_and(|r| r.op == "close");
        let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            request
                .map_err(|_| failure("protocol", "invalid request envelope"))
                .and_then(|r| handle(&r, &body))
        }))
        .unwrap_or_else(|_| Err(failure("panic", "SQL parser worker panicked")));
        let fatal = result
            .as_ref()
            .is_err_and(|e| e.kind == "protocol" || e.kind == "panic");
        let response = match result {
            Ok(value) => Response {
                protocol: 2,
                id,
                result: Some(value),
                error: None,
            },
            Err(error) => Response {
                protocol: 2,
                id,
                result: None,
                error: Some(error),
            },
        };
        if write_response(&mut output, &response).is_err() || close || fatal {
            break;
        }
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn regex_defaults_and_source_compile_limits() {
        for (pattern, haystack, matched) in [
            (r"^\w+$", "日本語", true),
            (r"^\d+$", "١٢", true),
            (r"(?x)^ a \s+ b $", "a b", true),
            (r"^[a-z&&[^aeiou]]+$", "bcdf", true),
            (r"^[a-z&&[^aeiou]]+$", "a", false),
        ] {
            let control = json!({"protocol":2,"id":1,"op":"regex_is_match","pattern":pattern});
            let request = parse_control(&serde_json::to_vec(&control).unwrap())
                .unwrap_or_else(|_| panic!("regex control"));
            let result =
                handle(&request, haystack.as_bytes()).unwrap_or_else(|_| panic!("regex operation"));
            let result = serde_json::to_value(result).unwrap();
            assert_eq!(result["regex_version"], "1.13.1");
            assert_eq!(result["matched"], matched);
            assert!(result["error"].is_null());
        }
        for pattern in ["a(?=b)", r"\w{1000}"] {
            let request: Request = serde_json::from_value(
                json!({"protocol":2,"id":1,"op":"regex_is_match","pattern":pattern}),
            )
            .unwrap();
            let result = handle(&request, b"x").unwrap_or_else(|_| panic!("compile error result"));
            let result = serde_json::to_value(result).unwrap();
            assert!(result["matched"].is_null());
            assert_eq!(result["error"], "invalid regular expression");
        }
        let request: Request = serde_json::from_value(
            json!({"protocol":2,"id":1,"op":"regex_is_match","pattern":"é".repeat(501)}),
        )
        .unwrap();
        let result = serde_json::to_value(
            handle(&request, b"x").unwrap_or_else(|_| panic!("pattern size result")),
        )
        .unwrap();
        assert_eq!(result["error"], "pattern is longer than 1000 characters");
    }
    #[test]
    fn regex_peer_body_cap_does_not_limit_sql_chunks() {
        let mut body = Vec::new();
        for _ in 0..17 {
            body.extend_from_slice(&(CHUNK_BYTES as u32).to_be_bytes());
            body.extend(vec![b'a'; CHUNK_BYTES]);
        }
        body.extend_from_slice(&0u32.to_be_bytes());
        assert!(read_chunks_limited(&mut body.as_slice(), Some(1 << 20)).is_err());
        assert_eq!(
            read_chunks(&mut body.as_slice()).unwrap().len(),
            17 * CHUNK_BYTES
        );
    }

    use super::*;
    #[test]
    fn streamed_response_length_and_ast_equal_upstream() {
        let request: Request =
            serde_json::from_value(json!({"protocol":2,"id":1,"op":"parse","dialect":"generic"}))
                .unwrap();
        let body = handle(&request, b"SELECT 18446744073709551615")
            .unwrap_or_else(|_| panic!("parse fixture"));
        let response = Response {
            protocol: 2,
            id: 1,
            result: Some(body),
            error: None,
        };
        let mut framed = Vec::new();
        write_response(&mut framed, &response).unwrap();
        let mut input = &framed[..];
        let header: Value = serde_json::from_slice(&read_frame(&mut input).unwrap()).unwrap();
        assert_eq!(header["status"], "result");
        let body = read_chunks(&mut input).unwrap();
        assert!(input.is_empty());
        let actual: Value = serde_json::from_slice(&body).unwrap();
        let expected =
            Parser::parse_sql(&GenericDialect {}, "SELECT 18446744073709551615").unwrap();
        assert_eq!(
            actual["statements"],
            serde_json::to_value(expected).unwrap()
        );
    }
    #[test]
    fn formatting_preserves_source_ast_beyond_json_value_depth() {
        let sql = format!(
            "SELECT * FROM c WHERE {}1{}",
            "f(".repeat(20),
            ")".repeat(20)
        );
        let statements = Parser::parse_sql(&GenericDialect {}, &sql).unwrap();
        let Statement::Query(query) = &statements[0] else {
            panic!("expected query")
        };
        let ast::SetExpr::Select(select) = query.body.as_ref() else {
            panic!("expected select")
        };
        let expr = select.selection.as_ref().unwrap();
        let raw = serde_json::to_vec(expr).unwrap();
        let rendered = format_node::<Expr>(&raw, "debug").unwrap_or_else(|error| {
            panic!("source-accepted AST formatting failed: {}", error.message)
        });
        assert_eq!(rendered, format!("{expr:?}"));
    }
    #[test]
    fn malformed_and_truncated_chunks_are_not_success() {
        for wire in [
            &[][..],
            &[0, 0, 0][..],
            &[0, 0, 0, 2, b'x'][..],
            &[0, 1, 0, 1][..],
        ] {
            assert!(read_chunks(&mut &wire[..]).is_err())
        }
    }
}
