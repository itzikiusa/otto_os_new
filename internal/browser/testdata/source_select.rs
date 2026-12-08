use scraper::{Html, Selector};
#[derive(Debug,thiserror::Error)]
pub enum EngineError { #[error("navigation failed: {0}")] Nav(String) }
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

