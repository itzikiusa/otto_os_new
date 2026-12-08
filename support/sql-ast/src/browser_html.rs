//! Pure HTML dependency adapter; no filesystem/network/URL/host capability.
//! Source copies and byte slices are recorded in Browser extract provenance.
use serde::Deserialize;
use serde_json::{json,Value};
mod extract {
//! HTML → text/markdown extraction. Pure-Rust, regex-free tag walk over the
//! `scraper` (html5ever) parse tree — no headless engine needed for pages
//! that don't require running scripts.

use ego_tree::NodeRef;
use scraper::{Html, Node};

/// Tags `readability` drops entirely (element + all descendants): noise that
/// is never part of the article body.
const NOISE_TAGS: &[&str] = &["script", "style", "nav", "footer", "header", "aside"];

/// Depth cap on the recursive tag walk. Untrusted HTML can nest thousands of
/// elements deep (accidentally or to attack a naive recursive parser); this
/// bounds stack growth instead of trusting the input. Cheap insurance — real
/// article markup never nests anywhere near this deep.
const MAX_WALK_DEPTH: usize = 256;

/// Convert HTML to a markdown-ish rendering: `<h1>`-`<h6>` become `#`..`######`
/// headings, `<li>` becomes a `- ` bullet, block elements get their own line.
/// `<script>`/`<style>` content is always dropped, independent of whether the
/// caller already ran `readability` first.
pub fn html_to_markdown(html: &str) -> String {
    let document = Html::parse_document(html);
    let mut out = String::new();
    walk_markdown(document.tree.root(), &mut out, &["script", "style"], 0);
    normalize(&out)
}

/// Strip script/style/nav/footer/header/aside subtrees and reconstruct the
/// remaining article-ish content as plain HTML (attributes dropped) — feed
/// the result to `html_to_markdown`, or display it directly.
pub fn readability(html: &str) -> String {
    let document = Html::parse_document(html);
    let mut out = String::new();
    walk_html(document.tree.root(), &mut out, NOISE_TAGS, 0);
    out.trim().to_string()
}

fn walk_markdown(node: NodeRef<'_, Node>, out: &mut String, skip: &[&str], depth: usize) {
    if depth > MAX_WALK_DEPTH {
        return;
    }
    match node.value() {
        Node::Element(el) => {
            let tag = el.name();
            if skip.contains(&tag) {
                return;
            }
            let heading_level = match tag {
                "h1" => Some(1),
                "h2" => Some(2),
                "h3" => Some(3),
                "h4" => Some(4),
                "h5" => Some(5),
                "h6" => Some(6),
                _ => None,
            };
            if let Some(level) = heading_level {
                out.push('\n');
                out.push_str(&"#".repeat(level));
                out.push(' ');
            } else if tag == "li" {
                out.push_str("\n- ");
            } else if matches!(tag, "td" | "th") && follows_cell(node) {
                // Cells of one row stay on one line, separated — not run
                // together ("NameAge").
                out.push_str(" | ");
            }
            for child in node.children() {
                walk_markdown(child, out, skip, depth + 1);
            }
            if heading_level.is_some() || is_block(tag) {
                out.push('\n');
            }
            if tag == "br" {
                out.push('\n');
            }
        }
        Node::Text(text) => out.push_str(text),
        _ => {
            for child in node.children() {
                walk_markdown(child, out, skip, depth + 1);
            }
        }
    }
}

fn walk_html(node: NodeRef<'_, Node>, out: &mut String, skip: &[&str], depth: usize) {
    if depth > MAX_WALK_DEPTH {
        return;
    }
    match node.value() {
        Node::Element(el) => {
            let tag = el.name();
            if skip.contains(&tag) {
                return;
            }
            out.push('<');
            out.push_str(tag);
            out.push('>');
            for child in node.children() {
                walk_html(child, out, skip, depth + 1);
            }
            out.push_str("</");
            out.push_str(tag);
            out.push('>');
        }
        // Re-escape: the text node holds DECODED characters, and this output
        // is parsed as HTML again — a tutorial's literal `&lt;div&gt;` must
        // stay text, not turn into (and vanish as) markup.
        Node::Text(text) => push_escaped(out, text),
        _ => {
            for child in node.children() {
                walk_html(child, out, skip, depth + 1);
            }
        }
    }
}

/// Append `text` with the three HTML-significant characters escaped.
fn push_escaped(out: &mut String, text: &str) {
    for ch in text.chars() {
        match ch {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            other => out.push(other),
        }
    }
}

/// Block-level tags that end their own line in the markdown rendering.
fn is_block(tag: &str) -> bool {
    matches!(
        tag,
        "p" | "div"
            | "li"
            | "tr"
            | "ul"
            | "ol"
            | "dl"
            | "dt"
            | "dd"
            | "table"
            | "section"
            | "article"
            | "main"
            | "blockquote"
            | "pre"
            | "figure"
            | "figcaption"
            | "hr"
    )
}

/// Whether a `<td>`/`<th>` has an earlier cell in the same row.
fn follows_cell(node: NodeRef<'_, Node>) -> bool {
    node.prev_siblings().any(|sibling| {
        sibling
            .value()
            .as_element()
            .is_some_and(|el| matches!(el.name(), "td" | "th"))
    })
}

/// Collapse the ragged whitespace the tag walk leaves behind: trim each
/// line, drop repeated blank lines, drop leading/trailing blanks.
fn normalize(s: &str) -> String {
    let mut lines: Vec<&str> = Vec::new();
    for raw in s.lines() {
        let trimmed = raw.trim();
        if trimmed.is_empty() {
            if lines.last().is_some_and(|l| !l.is_empty()) {
                lines.push("");
            }
        } else {
            lines.push(trimmed);
        }
    }
    while lines.first() == Some(&"") {
        lines.remove(0);
    }
    while lines.last() == Some(&"") {
        lines.pop();
    }
    lines.join("\n")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn markdown_strips_scripts_and_keeps_headings() {
        let html = "<html><head><script>evil()</script></head><body><h1>Title</h1><p>Body</p></body></html>";
        let md = html_to_markdown(html);
        assert!(md.contains("# Title") && md.contains("Body") && !md.contains("evil"));
    }

    #[test]
    fn markdown_keeps_list_items() {
        let html = "<ul><li>One</li><li>Two</li></ul>";
        let md = html_to_markdown(html);
        assert!(md.contains("- One") && md.contains("- Two"));
    }

    #[test]
    fn readability_drops_nav_and_footer() {
        let html = "<body><nav>Home | About</nav><article><h1>Story</h1><p>Text</p></article><footer>© 2026</footer></body>";
        let cleaned = readability(html);
        assert!(cleaned.contains("Story") && cleaned.contains("Text"));
        assert!(!cleaned.contains("Home") && !cleaned.contains("2026"));
    }

    #[test]
    fn readability_output_still_converts_to_markdown() {
        let html = "<body><header>Nav</header><article><h2>Headline</h2><p>Paragraph text</p></article></body>";
        let cleaned = readability(html);
        let md = html_to_markdown(&cleaned);
        assert!(md.contains("## Headline") && md.contains("Paragraph text") && !md.contains("Nav"));
    }

    #[test]
    fn escaped_markup_in_page_text_survives_readability() {
        let html = "<body><p>Use &lt;div&gt;hi&lt;/div&gt; &amp; &lt;script&gt;x()&lt;/script&gt;</p></body>";
        let md = html_to_markdown(&readability(html));
        assert!(md.contains("<div>hi</div>"), "{md}");
        assert!(md.contains("<script>x()</script>"), "{md}");
        assert!(md.contains(" & "), "{md}");
    }

    #[test]
    fn table_cells_stay_separated_and_blocks_break() {
        let html =
            "<table><tr><th>Name</th><th>Age</th></tr><tr><td>Ada</td><td>36</td></tr></table>\
                    <blockquote>Quote</blockquote><section>Next</section>";
        let md = html_to_markdown(html);
        assert!(md.contains("Name | Age"), "{md}");
        assert!(md.contains("Ada | 36"), "{md}");
        assert!(md.contains("Quote\nNext"), "{md}");
    }

    #[test]
    fn deeply_nested_html_does_not_blow_the_stack() {
        // Well past MAX_WALK_DEPTH; both walks must bail out instead of
        // recursing arbitrarily deep on untrusted input.
        let mut html = String::from("<body>");
        for _ in 0..5_000 {
            html.push_str("<div>");
        }
        html.push_str("<h1>Deep</h1>");
        for _ in 0..5_000 {
            html.push_str("</div>");
        }
        html.push_str("</body>");
        // Must simply return without panicking/overflowing the stack.
        let _ = html_to_markdown(&html);
        let _ = readability(&html);
    }
}

}
mod select {
use scraper::{Html, Selector};
#[derive(Debug)]
pub enum EngineError { Nav(String) }
#[derive(serde::Serialize)]
pub struct MatchedNode {pub selector:String,pub outer_html:String,pub text:String}
pub(crate) fn extract_title(html: &str) -> String {
    let document = Html::parse_document(html);
    let sel = Selector::parse("title").expect("static selector");
    let raw = document
        .select(&sel)
        .next()
        .map(|el| el.text().collect::<String>())
        .unwrap_or_default();
    raw.split_whitespace().collect::<Vec<_>>().join(" ")
}

/// Match count cap for [`BrowserService::query`] — a broad/unqualified
/// selector against a large page can otherwise match thousands of nodes.
const QUERY_MAX_MATCHES: usize = 500;

/// Per-match `outer_html` byte cap — a single matched node's full subtree
/// HTML (e.g. a broad selector landing on `<body>` or `<html>`) can otherwise
/// be the entire page.
const QUERY_MAX_OUTER_HTML_BYTES: usize = 16 * 1024;

/// Total collected-bytes cap across all matches (summed `outer_html` +
/// `text`) — stops accumulating once crossed, even if under
/// [`QUERY_MAX_MATCHES`], so many medium-sized matches can't add up to an
/// unbounded response either.
const QUERY_MAX_TOTAL_BYTES: usize = 1024 * 1024;

/// Marker appended to a truncated `outer_html` so a caller can tell the match
/// was cut rather than genuinely ending there.
const TRUNCATION_MARKER: &str = "…[truncated]";

fn parse_selector(selector: &str) -> Result<Selector, EngineError> {
    Selector::parse(selector)
        .map_err(|e| EngineError::Nav(format!("bad selector {selector:?}: {e:?}")))
}


/// Parse `html`, run `selector`, and collect a BOUNDED match list in one pass
/// (perf F7): at most [`QUERY_MAX_MATCHES`] entries, each `outer_html`
/// serialized into a writer that stops at [`QUERY_MAX_OUTER_HTML_BYTES`]
/// (char-boundary safe, [`TRUNCATION_MARKER`] appended), each `text` capped
/// at the bytes left in the budget, and collection stops as soon as the
/// running total passes [`QUERY_MAX_TOTAL_BYTES`]. Before this every match's
/// full subtree HTML was built first and capped afterwards — `*` on a 2 MB
/// page materialised every subtree (O(n²) memory against page size).
pub fn select_capped(html: &str, selector: &str) -> Result<Vec<MatchedNode>, EngineError> {
    let sel = parse_selector(selector)?;
    let document = Html::parse_document(html);
    let mut out = Vec::new();
    let mut total = 0usize;
    for el in document.select(&sel) {
        if out.len() >= QUERY_MAX_MATCHES || total >= QUERY_MAX_TOTAL_BYTES {
            break;
        }
        let outer_html = bounded_outer_html(&el, QUERY_MAX_OUTER_HTML_BYTES);
        let text = bounded_text(&el, QUERY_MAX_TOTAL_BYTES - total);
        total += outer_html.len() + text.len();
        out.push(MatchedNode {
            selector: selector.to_string(),
            outer_html,
            text,
        });
    }
    Ok(out)
}

/// An `io::Write` that refuses to grow past `cap` bytes — html5ever's
/// serializer aborts on the first refused write, so a huge subtree is never
/// serialized whole.
struct CappedBuf {
    buf: Vec<u8>,
    cap: usize,
    overflowed: bool,
}

impl std::io::Write for CappedBuf {
    fn write(&mut self, data: &[u8]) -> std::io::Result<usize> {
        let room = self.cap.saturating_sub(self.buf.len());
        if data.len() > room {
            self.buf.extend_from_slice(&data[..room]);
            self.overflowed = true;
            return Err(std::io::Error::other("query byte budget spent"));
        }
        self.buf.extend_from_slice(data);
        Ok(data.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

fn bounded_outer_html(el: &scraper::ElementRef<'_>, cap: usize) -> String {
    use html5ever::serialize::{serialize, SerializeOpts, TraversalScope};
    let mut w = CappedBuf {
        buf: Vec::new(),
        cap,
        overflowed: false,
    };
    let opts = SerializeOpts {
        scripting_enabled: false,
        traversal_scope: TraversalScope::IncludeNode,
        create_missing_parent: false,
    };
    let _ = serialize(&mut w, el, opts);
    let overflowed = w.overflowed;
    let mut s = match String::from_utf8(w.buf) {
        Ok(s) => s,
        // The cut landed inside a multi-byte char: keep the valid prefix.
        Err(e) => {
            let valid = e.utf8_error().valid_up_to();
            let mut bytes = e.into_bytes();
            bytes.truncate(valid);
            String::from_utf8(bytes).unwrap_or_default()
        }
    };
    if overflowed {
        s.push_str(TRUNCATION_MARKER);
    }
    s
}

/// The element's text nodes joined by single spaces, stopping at `cap` bytes
/// (char-boundary safe).
fn bounded_text(el: &scraper::ElementRef<'_>, cap: usize) -> String {
    let mut out = String::new();
    for (i, chunk) in el.text().enumerate() {
        if i > 0 {
            out.push(' ');
        }
        out.push_str(chunk);
        if out.len() >= cap {
            truncate_at_char_boundary(&mut out, cap);
            break;
        }
    }
    out
}

fn truncate_at_char_boundary(s: &mut String, cap: usize) {
    if s.len() <= cap {
        return;
    }
    let mut cut = cap;
    while cut > 0 && !s.is_char_boundary(cut) {
        cut -= 1;
    }
    s.truncate(cut);
}


}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct HtmlBody {html:String}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct SelectBody {html:String,selector:String}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct SelectorBody {selector:String}
fn parse<T:serde::de::DeserializeOwned>(body:&[u8])->Result<T,String>{
 serde_json::from_slice(body).map_err(|_|"invalid HTML operation body".to_string())
}
/// Complete per-operation result, including dependency/wrapper identity. Invalid
/// CSS is source syntax in a result; invalid protocol bodies are Err only.
pub fn handle(op:&str,body:&[u8])->Result<Value,String>{
 let result=match op {
  "html_extract"=>{let req:HtmlBody=parse(body)?;let clean=extract::readability(&req.html);json!({"title":select::extract_title(&req.html),"markdown":extract::html_to_markdown(&clean),"readability":clean,"direct_markdown":extract::html_to_markdown(&req.html)})},
  "html_select"=>{let req:SelectBody=parse(body)?;
    match diagnostics::parse(&req.selector)? {
      Err(debug)=>json!({"matches":null,"error":format!("bad selector {:?}: {}",req.selector,debug)}),
      Ok(_)=>match select::select_capped(&req.html,&req.selector){Ok(matches)=>json!({"matches":matches,"error":null}),Err(select::EngineError::Nav(_))=>return Err("latest selector parser disagrees after diagnostic validation".to_string())}
    }
  },
  "html_check_selector"=>{let req:SelectorBody=parse(body)?;let error=if req.selector.trim().is_empty(){Some("selector is required".to_string())}else{diagnostics::parse(&req.selector)?.err().map(|debug|format!("invalid CSS selector {:?}: {}",req.selector,debug))};json!({"error":error})},
  "html_markdown"=>{let req:HtmlBody=parse(body)?;json!({"text":extract::html_to_markdown(&req.html)})},
  _=>return Err("unsupported HTML operation".to_string()),
 };
 Ok(json!({"html_parser_version":{"wrapper":1,"scraper":"0.29.0","ego_tree":"0.11.1","html5ever":"0.40.1"},"html":result}))
}

#[cfg(test)]
mod protocol_tests {
 use super::*;
 #[test]
 fn html_body_contract_rejects_unknown_duplicate_missing_and_types(){
  for (op,body) in [
   ("html_extract",r#"{}"#),
   ("html_extract",r#"{"html":null}"#),
   ("html_extract",r#"{"html":"a","html":"b"}"#),
   ("html_extract",r#"{"html":"a","url":"file:///private"}"#),
   ("html_select",r#"{"html":"a"}"#),
   ("html_select",r#"{"html":"a","selector":1}"#),
   ("html_check_selector",r#"{"selector":"p","html":"x"}"#),
  ] {assert!(handle(op,body.as_bytes()).is_err());}
  assert!(handle("html_extract",&[0xff]).is_err());
 }
 #[test]
 fn source_css_errors_are_results_not_protocol_failures(){
  let a=handle("html_select",br#"{"html":"<p>x</p>","selector":"["}"#).unwrap();
  assert_eq!(a["html"]["error"],r#"bad selector "[": EndOfLine"#);
  assert!(a["html"]["matches"].is_null());
  let b=handle("html_check_selector",br#"{"selector":""}"#).unwrap();
  assert_eq!(b["html"]["error"],"selector is required");
 }
}

// Only error presentation is adapted. Latest scraper remains the matcher and
// both parsers must agree on acceptance before any result is returned.
mod diagnostics {
    use std::cell::RefCell;
    use cssparser::{BasicParseErrorKind, CowRcStr, ParseError, ParseErrorKind, Parser, Token};
    use selectors::parser::{ParseRelative, SelectorList, SelectorParseErrorKind};

    #[derive(Debug)]
    enum Detail {
        Kind(SelectorParseErrorKind),
        Unsupported(String),
    }
    impl From<SelectorParseErrorKind> for Detail {
        fn from(kind: SelectorParseErrorKind) -> Self { Self::Kind(kind) }
    }
    #[derive(Default)]
    struct PreservingParser { namespace: RefCell<Option<String>> }
    impl<'i> selectors::parser::Parser<'i> for PreservingParser {
        type Impl = scraper::selector::Simple;
        type Error = Detail;
        fn parse_is_and_where(&self)->bool { true }
        fn parse_has(&self)->bool { true }
        fn parse_non_ts_pseudo_class(&self,name:CowRcStr<'i>)->Result<scraper::selector::NonTSPseudoClass,ParseError<Detail>> {
            Err(ParseError::custom(Detail::Unsupported(name.as_ref().to_string())))
        }
        fn parse_non_ts_functional_pseudo_class(&self,name:CowRcStr<'i>,_:&mut Parser<'i>,_:bool)->Result<scraper::selector::NonTSPseudoClass,ParseError<Detail>> {
            Err(ParseError::custom(Detail::Unsupported(name.as_ref().to_string())))
        }
        fn parse_pseudo_element(&self,name:CowRcStr<'i>)->Result<scraper::selector::PseudoElement,ParseError<Detail>> {
            Err(ParseError::custom(Detail::Unsupported(name.as_ref().to_string())))
        }
        fn parse_functional_pseudo_element(&self,name:CowRcStr<'i>,_:&mut Parser<'i>)->Result<scraper::selector::PseudoElement,ParseError<Detail>> {
            Err(ParseError::custom(Detail::Unsupported(name.as_ref().to_string())))
        }
        fn namespace_for_prefix(&self,prefix:&scraper::selector::CssLocalName)->Option<html5ever::Namespace> {
            *self.namespace.borrow_mut()=Some(prefix.0.to_string());None
        }
    }
    fn token_kind(kind:SelectorParseErrorKind,token:&Token<'_>)->Result<String,String> {
        use SelectorParseErrorKind::*;
        let output=match kind {
            PseudoElementExpectedColon=>format!("ExpectedColonOnPseudoElement({token:?})"),
            PseudoElementExpectedIdent=>format!("ExpectedIdentityOnPseudoElement({token:?})"),
            UnexpectedIdent=>match token {Token::Ident(value)=>format!("UnexpectedSelectorParseError(UnexpectedIdent({value:?}))"),_=>return Err("selector identifier diagnostic lost token identity".into())},
            NoQualifiedNameInAttributeSelector|UnexpectedTokenInAttributeSelector|NoIdentForPseudo|ExpectedBarInAttr|BadValueInAttr|InvalidQualNameInAttr|ExplicitNamespaceUnexpectedToken|ClassNeedsIdent=>format!("UnexpectedSelectorParseError({kind:?}({token:?}))"),
            // These payload-bearing kinds must be captured by the parser hooks.
            ExpectedNamespace|UnsupportedPseudoClassOrElement=>return Err("selector diagnostic hook did not retain payload".into()),
            other=>format!("UnexpectedSelectorParseError({other:?})"),
        };Ok(output)
    }
    /// Outer Err is infrastructure/adapter disagreement. Inner Err is the exact
    /// source-style Debug suffix for a grammar-invalid selector.
    pub fn parse(source:&str)->Result<Result<scraper::Selector,String>,String> {
        let upstream=scraper::Selector::parse(source);
        let hooks=PreservingParser::default();
        let mut input=Parser::new(source);
        let detailed=SelectorList::<scraper::selector::Simple>::parse(&hooks,&mut input,ParseRelative::No);
        if upstream.is_ok()!=detailed.is_ok(){return Err("latest HTML selector grammar disagrees with diagnostic parser".into())}
        match detailed {
            Ok(_)=>Ok(Ok(upstream.map_err(|_|"selector agreement lost".to_string())?)),
            Err(error)=>{
                let token=input.last_token();
                let text=match error.kind {
                    ParseErrorKind::Basic(BasicParseErrorKind::UnexpectedToken)=>format!("UnexpectedToken({token:?})"),
                    ParseErrorKind::Basic(BasicParseErrorKind::EndOfInput)=>"EndOfLine".to_string(),
                    ParseErrorKind::Basic(BasicParseErrorKind::AtRuleInvalid)=>match token {Token::AtKeyword(name)=>format!("InvalidAtRule({:?})",name.as_ref()),_=>return Err("selector at-rule diagnostic lost token identity".into())},
                    ParseErrorKind::Basic(BasicParseErrorKind::AtRuleBodyInvalid)=>"InvalidAtRuleBody".to_string(),
                    ParseErrorKind::Basic(BasicParseErrorKind::QualifiedRuleInvalid)=>"QualRuleInvalid".to_string(),
                    ParseErrorKind::Basic(BasicParseErrorKind::TooManyNestedBlocks)=>"TooManyNestedBlocks".to_string(),
                    ParseErrorKind::Custom(Detail::Unsupported(name))=>format!("UnexpectedSelectorParseError(UnsupportedPseudoClassOrElement({name:?}))"),
                    ParseErrorKind::Custom(Detail::Kind(SelectorParseErrorKind::ExpectedNamespace))=>{
                        let name=hooks.namespace.into_inner().ok_or_else(||"selector namespace diagnostic lost prefix".to_string())?;
                        format!("UnexpectedSelectorParseError(ExpectedNamespace({name:?}))")
                    },
                    ParseErrorKind::Custom(Detail::Kind(kind))=>token_kind(kind,token)?,
                };
                Ok(Err(text))
            }
        }
    }
}

#[cfg(test)]
mod diagnostic_tests {
    use super::*;
    #[test]
    fn payloads_survive_nested_cleanup_and_forgiving_earlier_errors() {
        for (selector,expected) in [
            ("div[a=x z]",r#"UnexpectedToken(Ident("z"))"#),
            (":nth-child(no) trailing",r#"UnexpectedToken(Ident("no"))"#),
            (":is(:nth-child(no),p):nth-child(wrong)",r#"UnexpectedToken(Ident("wrong"))"#),
            (":is(:madeup,p):checked",r#"UnexpectedSelectorParseError(UnsupportedPseudoClassOrElement("checked"))"#),
            ("ns|p,ns2|q",r#"UnexpectedSelectorParseError(ExpectedNamespace("ns"))"#),
        ] {
            assert_eq!(diagnostics::parse(selector).unwrap().unwrap_err(),expected);
        }
        assert!(diagnostics::parse(":is(:madeup,p)").unwrap().is_ok());
    }
}
