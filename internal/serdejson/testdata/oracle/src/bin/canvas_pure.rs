//! Source-text pure Canvas oracle; fixture-only, never a daemon or engine.
//! Exact source modules/slices are pinned by canvas-oracle-provenance.json.
use serde::{Deserialize,Serialize};
use serde_json::{json,Value};
use std::io::{self,Read};
extern crate self as otto_core;
#[path = "/Users/otto-dev/claude_ade_new/.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-canvas/src/types.rs"]
pub mod types;
#[path = "/Users/otto-dev/claude_ade_new/.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-design/src/format/excalidraw.rs"]
pub mod excalidraw;
#[path = "/Users/otto-dev/claude_ade_new/.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-core/src/text.rs"]
pub mod text;
#[path = "/Users/otto-dev/claude_ade_new/.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-agent-run/src/fence.rs"]
pub mod fence;
use fence::extract_fenced;
#[derive(Debug, Default, Serialize)]
pub struct AssistResult {
    /// Excalidraw element SKELETON (when the scene's format is `excalidraw`):
    /// `{ "elements": [...] }`. The app turns it into editable shapes.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub excalidraw: Option<Value>,
    /// A mermaid diagram source (the default format — clean auto-layout).
    pub mermaid: Option<String>,
    /// A D2 diagram source (when the scene's format is `d2`).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub d2: Option<String>,
    /// The scene's source format: `mermaid` | `excalidraw` | `d2`. Lets the UI
    /// pick the render path without sniffing.
    pub format: String,
    /// Freeform nodes, when the agent produced tier-2 JSON instead of mermaid.
    pub nodes: Vec<Value>,
    /// Connectors for the freeform nodes.
    pub edges: Vec<Value>,
    /// A short human note (the agent's prose, or an error explanation).
    pub note: String,
}
fn doc_format(doc: &Value) -> String {
    doc.get("format")
        .and_then(|f| f.as_str())
        .filter(|f| *f == "mermaid" || *f == "excalidraw" || *f == "d2")
        .unwrap_or("mermaid")
        .to_string()
}
fn current_source(doc: &Value, format: &str) -> String {
    doc.get("source")
        .and_then(|s| s.as_str())
        .filter(|s| !s.trim().is_empty())
        .map(|s| s.to_string())
        .unwrap_or_else(|| base_source(format))
}
fn base_source(format: &str) -> String {
    match format {
        "excalidraw" => {
            "{\n  \"type\": \"excalidraw\",\n  \"version\": 2,\n  \"source\": \"otto\",\n  \"elements\": []\n}\n"
                .to_string()
        }
        "d2" => "direction: right\n".to_string(),
        _ => "flowchart TD\n".to_string(),
    }
}
fn file_name(format: &str) -> &'static str {
    match format {
        "excalidraw" => "canvas.json",
        "d2" => "canvas.d2",
        _ => "canvas.mermaid",
    }
}
fn build_doc(base: &Value, format: &str, source: &str) -> Value {
    let mut doc = match base {
        Value::Object(m) => m.clone(),
        _ => serde_json::Map::new(),
    };
    doc.entry("type")
        .or_insert_with(|| Value::from("otto-canvas"));
    doc.entry("version").or_insert_with(|| Value::from(1));
    doc.insert("format".into(), Value::from(format));
    doc.insert("source".into(), Value::from(source));
    Value::Object(doc)
}
fn inline_source(current: &str) -> String {
    if current.len() <= INLINE_SOURCE_MAX {
        current.to_string()
    } else {
        format!(
            "(large — {} bytes; READ the file before editing it)",
            current.len()
        )
    }
}
fn result_for(format: &str, source: &str, note: String) -> AssistResult {
    let mut r = AssistResult {
        format: format.to_string(),
        note,
        ..Default::default()
    };
    match format {
        "excalidraw" => r.excalidraw = serde_json::from_str(source).ok(),
        "d2" => r.d2 = Some(source.to_string()),
        _ => r.mermaid = Some(source.to_string()),
    }
    r
}
fn build_assist_prompt(user_prompt: &str, format: &str, file: &str, current: &str) -> String {
    let shown = inline_source(current);
    if format == "excalidraw" {
        return format!(
            "OTTO_TASK: canvas_assist\n\
             You are drawing on an EXCALIDRAW canvas by EDITING the file `{file}` in your working \
             directory. WRITE THE COMPLETE diagram each time as \
             `{{\"type\":\"excalidraw\",\"elements\":[ ... ]}}` using ONLY the SIMPLIFIED element \
             form below — the app expands it into a real Excalidraw scene (binds labels, ROUTES \
             arrows). Re-express any existing elements in this simplified form + apply the change. \
             Images, freehand strokes, lines and frames on the board are NOT in the file — the app \
             keeps them automatically; never try to recreate them.\n\n\
             CRITICAL — write EVERY element simplified. NEVER include `seed`, `versionNonce`, \
             `version`, `index`, `updated`, `boundElements`, `containerId`, or arrow `points`/\
             `x`/`y`. Put a shape's text in its own `label`; put an arrow's text in the ARROW's \
             `label`. Do NOT create separate `text` elements for shape/arrow labels (that scatters \
             them). Valid JSON only.\n\n\
             SIMPLIFIED ELEMENTS:\n\
             - Shape: {{\"type\":\"rectangle\"|\"ellipse\"|\"diamond\",\"id\":\"n1\",\"x\":int,\"y\":int,\
             \"width\":int,\"height\":int,\"backgroundColor\":\"#hex\",\"strokeColor\":\"#hex\",\
             \"fillStyle\":\"solid\",\"roundness\":{{\"type\":3}},\
             \"label\":{{\"text\":\"...\",\"fontSize\":16,\"fontFamily\":2}}}}\n\
             - Arrow (NO coordinates — routed by node id): {{\"type\":\"arrow\",\
             \"start\":{{\"id\":\"n1\"}},\"end\":{{\"id\":\"n2\"}},\"strokeColor\":\"#94a3b8\",\
             \"label\":{{\"text\":\"yes\"}}}}\n\
             - Standalone caption only (not a shape/arrow label): {{\"type\":\"text\",\"x\":int,\
             \"y\":int,\"text\":\"...\",\"fontSize\":20}}\n\
             - fontFamily 3 = code (monospace); for a CODE BLOCK use a rectangle backgroundColor \
             #0f172a + a fontFamily:3 label with the real code (\\n between lines).\n\n\
             LAYOUT: every shape needs explicit x/y; lay nodes left→right or top→down, ~80px \
             apart, NO overlaps, unique id per node, size boxes to their text (width ~= 28 + \
             9*chars, height ~= 28 + 22*lines), colour-code by role (start green, process indigo, \
             decision amber DIAMOND, error red), prefix labels with a fitting emoji.\n\n\
             The file currently contains:\n{shown}\n\n\
             Reply with ONE short sentence describing what you changed.\n\n\
             Request: {user_prompt}\n"
        );
    }
    if format == "d2" {
        return format!(
            "OTTO_TASK: canvas_assist\n\
             You are drawing a diagram by EDITING the D2 file `{file}` in your working directory. \
             Read it, make the requested change IN PLACE, and save it. Keep refining this SAME file \
             across the conversation. The file must always hold ONE COMPLETE, valid D2 diagram (no \
             ``` fences inside the file).\n\n\
             D2 SYNTAX — the key shapes you'll need:\n\
             - Containers (nesting): `server: {{ api; db }}` — a shape becomes a container the \
             moment it has children; reference nested shapes with dotted paths (`server.api`).\n\
             - Edges + labels: `a -> b: label`; chained edges: `a -> b -> c`.\n\
             - Layout direction: `direction: right` (pipelines/architecture) or `direction: down` \
             (default, hierarchies).\n\
             - Shapes: `shape: sql_table` (schemas — with typed rows: `users: {{ shape: sql_table; \
             id: int; email: string }}`), `shape: sequence_diagram` (message flows), `shape: cylinder` \
             (data stores), `shape: queue` (message queues), `shape: person` (actors), plus \
             `circle`/`diamond`/`hexagon`/`cloud`/`page`/`step` for everything else.\n\
             - Classes (reusable styles): `classes: {{ critical: {{ style: {{ fill: \"#fee2e2\"; \
             stroke: \"#dc2626\" }} }} }}` then apply with `db.class: critical`.\n\
             - Inline styling: `style.fill`, `style.stroke`, `style.font-color` on any shape.\n\
             - Icons (optional): `icon: https://icons.terrastruct.com/...` alongside a shape.\n\
             - Layout hints: `near: top-right` pins a shape; `grid-rows`/`grid-columns` on a \
             container lay its children in a grid.\n\n\
             Be accurate but keep labels short. Valid D2 only.\n\n\
             The file currently contains:\n{shown}\n\n\
             Reply with ONE short sentence describing what you changed.\n\n\
             Request: {user_prompt}\n"
        );
    }
    format!(
        "OTTO_TASK: canvas_assist\n\
         You are drawing a diagram by EDITING the MERMAID file `{file}` in your working directory. \
         Read it, make the requested change IN PLACE, and save it. Keep refining this SAME file \
         across the conversation. The file must always hold ONE COMPLETE, valid Mermaid diagram \
         (no ``` fences inside the file).\n\n\
         Pick the BEST diagram type for the request: `flowchart TD`/`LR` for processes & \
         architecture, `sequenceDiagram` for call/message flows, `classDiagram` for data models / \
         UML, `erDiagram` for schemas, `stateDiagram-v2` for state machines.\n\n\
         STYLE — clean + presentation-grade (flowcharts especially):\n\
         - Short labels with a leading emoji icon, e.g. `A[\"🚀 Start\"]`.\n\
         - Decisions are rhombus nodes `B{{\"❓ Valid?\"}}` with LABELLED edges `B -->|yes| C` / \
         `B -->|no| E`; include error/retry paths.\n\
         - Group related steps with `subgraph` lanes (Client / API / Data).\n\
         - Colour-code flowchart nodes with classDef + class AT THE END:\n\
         `classDef start fill:#dcfce7,stroke:#16a34a,color:#064e3b;`\n\
         `classDef process fill:#eef2ff,stroke:#6366f1,color:#1e1b4b;`\n\
         `classDef decision fill:#fef9c3,stroke:#ca8a04,color:#422006;`\n\
         `classDef data fill:#ecfeff,stroke:#0891b2,color:#083344;`\n\
         `classDef error fill:#fee2e2,stroke:#dc2626,color:#7f1d1d;`\n\
         then assign with `class A,B start;`.\n\
         - Be accurate but keep node text short. Valid Mermaid only.\n\n\
         The file currently contains:\n{shown}\n\n\
         Reply with ONE short sentence describing what you changed.\n\n\
         Request: {user_prompt}\n"
    )
}
fn parse_assist(raw: &str) -> AssistResult {
    if let Some(src) = extract_fenced(raw, "d2") {
        return AssistResult {
            d2: Some(src),
            note: prose_before_fence(raw),
            ..Default::default()
        };
    }
    if let Some(src) = extract_fenced(raw, "mermaid") {
        return AssistResult {
            mermaid: Some(src),
            note: prose_before_fence(raw),
            ..Default::default()
        };
    }
    // Only a non-empty `elements` or `nodes` object is a diagram: a `{}` or a
    // quoted config snippet earlier in the reply must not shadow it
    // (backend-correctness-6-04).
    let non_empty = |v: &Value, key: &str| {
        v.get(key)
            .and_then(Value::as_array)
            .is_some_and(|a| !a.is_empty())
    };
    if let Some(v) = otto_core::text::extract_json_where(raw, |v| {
        non_empty(v, "elements") || non_empty(v, "nodes")
    }) {
        if non_empty(&v, "elements") {
            return AssistResult {
                excalidraw: Some(v),
                note: prose_before_fence(raw),
                ..Default::default()
            };
        }
        let nodes = v
            .get("nodes")
            .and_then(|n| n.as_array())
            .cloned()
            .unwrap_or_default();
        if !nodes.is_empty() {
            let edges = v
                .get("edges")
                .and_then(|e| e.as_array())
                .cloned()
                .unwrap_or_default();
            return AssistResult {
                nodes,
                edges,
                note: prose_before_fence(raw),
                ..Default::default()
            };
        }
    }
    AssistResult {
        note: raw.trim().to_string(),
        ..Default::default()
    }
}
fn prose_before_fence(raw: &str) -> String {
    let cut = raw.find("```").unwrap_or(raw.len());
    let prose = raw[..cut].trim();
    if prose.is_empty() {
        "Updated the canvas.".to_string()
    } else {
        prose.to_string()
    }
}
const INLINE_SOURCE_MAX:usize=12_000;
pub const FILE_REF_PREFIX:&str="otto-canvas-file:";
struct ExtFile {
    sha256: String,
    mime: String,
    data_url: String,
}
struct Externalized {
    doc: String,
    format: Option<String>,
    files: Vec<ExtFile>,
    /// Every file ref the output doc holds (new and pre-existing), sorted.
    refs: Vec<String>,
}
fn has_inline_files(doc: &str) -> bool {
    doc.match_indices("dataURL").any(|(i, m)| {
        let rest = doc[i + m.len()..].trim_start_matches(['\\', '"', ':', ' ']);
        rest.starts_with("data:")
    })
}
fn scan_refs(doc: &str) -> Vec<String> {
    let mut out: Vec<String> = doc
        .match_indices(FILE_REF_PREFIX)
        .filter_map(|(i, m)| doc.get(i + m.len()..i + m.len() + 64))
        .filter(|h| h.bytes().all(|b| b.is_ascii_hexdigit()))
        .map(str::to_string)
        .collect();
    out.sort();
    out.dedup();
    out
}
fn externalize_files(doc: &str) -> Externalized {
    use sha2::{Digest, Sha256};
    let unchanged = |format: Option<String>| Externalized {
        doc: doc.to_string(),
        format,
        files: Vec::new(),
        refs: scan_refs(doc),
    };
    let Ok(mut outer) = serde_json::from_str::<serde_json::Value>(doc) else {
        return unchanged(None);
    };
    let format = outer
        .get("format")
        .and_then(|f| f.as_str())
        .map(str::to_string);
    if format.as_deref() != Some("excalidraw") {
        return unchanged(format);
    }
    let Some(src) = outer.get("source").and_then(|s| s.as_str()) else {
        return unchanged(format);
    };
    let Ok(mut scene) = serde_json::from_str::<serde_json::Value>(src) else {
        return unchanged(format);
    };
    let mut files = Vec::new();
    if let Some(map) = scene.get_mut("files").and_then(|f| f.as_object_mut()) {
        for entry in map.values_mut() {
            let Some(obj) = entry.as_object_mut() else {
                continue;
            };
            let Some(data_url) = obj.get("dataURL").and_then(|d| d.as_str()) else {
                continue;
            };
            if data_url.starts_with(FILE_REF_PREFIX) {
                continue;
            }
            let sha256 = hex::encode(Sha256::digest(data_url.as_bytes()));
            let mime = obj
                .get("mimeType")
                .and_then(|m| m.as_str())
                .unwrap_or("")
                .to_string();
            files.push(ExtFile {
                sha256: sha256.clone(),
                mime,
                data_url: data_url.to_string(),
            });
            obj.insert(
                "dataURL".into(),
                serde_json::Value::String(format!("{FILE_REF_PREFIX}{sha256}")),
            );
        }
    }
    if files.is_empty() {
        return unchanged(format);
    }
    outer["source"] = serde_json::Value::String(scene.to_string());
    let doc = outer.to_string();
    let refs = scan_refs(&doc);
    Externalized {
        doc,
        format,
        files,
        refs,
    }
}
fn rehydrate_files(doc: &str, files: &std::collections::HashMap<String, String>) -> String {
    let Ok(mut outer) = serde_json::from_str::<serde_json::Value>(doc) else {
        return doc.to_string();
    };
    let Some(src) = outer.get("source").and_then(|s| s.as_str()) else {
        return doc.to_string();
    };
    let Ok(mut scene) = serde_json::from_str::<serde_json::Value>(src) else {
        return doc.to_string();
    };
    if let Some(map) = scene.get_mut("files").and_then(|f| f.as_object_mut()) {
        for entry in map.values_mut() {
            let Some(obj) = entry.as_object_mut() else {
                continue;
            };
            let sha = obj
                .get("dataURL")
                .and_then(|d| d.as_str())
                .and_then(|d| d.strip_prefix(FILE_REF_PREFIX))
                .map(str::to_string);
            if let Some(data) = sha.and_then(|s| files.get(&s)) {
                obj.insert("dataURL".into(), serde_json::Value::String(data.clone()));
            }
        }
    }
    outer["source"] = serde_json::Value::String(scene.to_string());
    outer.to_string()
}

fn main(){
 let mut input=String::new();io::stdin().read_to_string(&mut input).expect("synthetic stdin");
 let cases:Vec<Value>=serde_json::from_str(&input).expect("fixture array");
 let output:Vec<Value>=cases.into_iter().map(|v|{
  let op=v["op"].as_str().expect("op");let name=v["name"].as_str().unwrap_or("");
  let result=match op{
   "create_req"=>match serde_json::from_str::<types::CreateSceneReq>(v["raw"].as_str().unwrap()){
    Ok(r)=>json!({"ok":true,"title":r.title,"doc_text":r.doc.map(types::raw_doc),"story_id":r.story_id,"provider":r.provider,"section":r.section}),Err(e)=>json!({"ok":false,"error":e.to_string()})},
   "update_req"=>match serde_json::from_str::<types::UpdateSceneReq>(v["raw"].as_str().unwrap()){
    Ok(r)=>json!({"ok":true,"title":r.title,"doc_text":r.doc.map(types::raw_doc),"thumbnail":r.thumbnail,"provider":r.provider,"section":r.section,"story_id":r.story_id}),Err(e)=>json!({"ok":false,"error":e.to_string()})},
   "empty_doc"=>json!({"doc":types::empty_doc(v["title"].as_str().unwrap()),"doc_text":types::empty_doc(v["title"].as_str().unwrap()).to_string()}),
   "split"=>{let(view,keep)=excalidraw::split_excalidraw(v["source"].as_str().unwrap());let merged=v.get("agent").and_then(Value::as_str).map(|a|excalidraw::merge_excalidraw(a,&keep));json!({"view":view,"kept":keep.elements,"extras":keep.extras,"empty":keep.is_empty(),"merged":merged})},
   "helpers"=>{let doc=v.get("doc").cloned().unwrap_or(Value::Null);let fmt=v.get("format").and_then(Value::as_str).unwrap_or("mermaid");let source=v.get("source").and_then(Value::as_str).unwrap_or("");let built=build_doc(&doc,fmt,source);json!({"format":doc_format(&doc),"current":current_source(&doc,fmt),"base":base_source(fmt),"file":file_name(fmt),"built":built,"built_text":built.to_string(),"inline":inline_source(source)})},
   "result"=>serde_json::to_value(result_for(v["format"].as_str().unwrap(),v["source"].as_str().unwrap(),v["note"].as_str().unwrap_or("").to_owned())).unwrap(),
   "parse"=>serde_json::to_value(parse_assist(v["raw"].as_str().unwrap())).unwrap(),
   "prompt"=>json!({"prompt":build_assist_prompt(v["request"].as_str().unwrap(),v["format"].as_str().unwrap(),v["file"].as_str().unwrap(),v["source"].as_str().unwrap())}),
   "files"=>{let src=v["source"].as_str().unwrap();let ext=externalize_files(src);let files:Vec<Value>=ext.files.iter().map(|f|json!({"sha256":f.sha256,"mime":f.mime,"data_url":f.data_url})).collect();let contents=ext.files.iter().map(|f|(f.sha256.clone(),f.data_url.clone())).collect();json!({"has_inline":has_inline_files(src),"doc":ext.doc,"format":ext.format,"files":files,"refs":ext.refs,"rehydrated":rehydrate_files(&ext.doc,&contents)})},
   _=>panic!("unknown pure op")
  };json!({"name":name,"op":op,"result":result})
 }).collect();
 println!("{}",serde_json::to_string_pretty(&output).unwrap());
}
