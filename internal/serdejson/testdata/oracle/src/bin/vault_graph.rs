//! Pure source graph oracle: source text slices below are copied verbatim.
//! No VaultEngine construction, database, filesystem, runtime or user state.
use std::collections::{HashMap,HashSet};
use serde::Deserialize;
use serde_json::json;
use std::io::{self,Read};
#[path = "/Users/otto-dev/claude_ade_new/.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d/crates/otto-vault/src/types.rs"]
mod types;
use types::*;
#[derive(Debug)] enum Error {Invalid(String),NotFound(String)}
type Result<T> = std::result::Result<T,Error>;
struct VaultEngine;
// engine.rs SHA256 865690277b3f5b3245f4d04d6c2f7b69782f8c5852d1507c302bda8267268aa4
const DEFAULT_EDGE_BUDGET:usize=2_000_000;
impl VaultEngine {
    pub(crate) fn check_rel(path: &str) -> Result<String> {
        let p = path.trim().trim_start_matches("./");
        if p.is_empty() {
            return Err(Error::Invalid("empty path".into()));
        }
        if p.starts_with('/') || p.contains('\\') || p.contains('\0') || p.len() > 1024 {
            return Err(Error::Invalid(format!("invalid path: {path}")));
        }
        for seg in p.split('/') {
            if seg == ".." || seg == "." || seg.is_empty() {
                return Err(Error::Invalid(format!("invalid path: {path}")));
            }
            if seg.starts_with('.') {
                return Err(Error::Invalid(format!(
                    "hidden segments are not allowed: {path}"
                )));
            }
        }
        Ok(p.to_string())
    }

}
fn assemble_graph(
    notes: &[(String, String, Option<String>, bool)],
    edges_raw: &[(String, String, String)],
    tag_rows: &[(String, String)],
    ghost_rows: Vec<(String, String)>,
    o: &GraphOpts,
) -> Result<GraphPayload> {
    {
        let include_reserved = o.reserved;
        let orphans_ok = o.orphans.unwrap_or(true);

        let mut note_tags: HashMap<&str, Vec<String>> = HashMap::new();
        for (p, tag) in tag_rows {
            note_tags.entry(p.as_str()).or_default().push(tag.clone());
        }

        // Node table: notes first.
        let mut index: HashMap<String, u32> = HashMap::new();
        let mut nodes = NodeTable::default();
        for (p, t, ty, reserved) in notes {
            if *reserved && !include_reserved {
                continue;
            }
            let service = p
                .split_once('/')
                .map(|(d, _)| d.to_string())
                .unwrap_or_else(|| SERVICE_ROOT.into());
            let i = nodes.push(
                p.clone(),
                t.clone(),
                if *reserved { NODE_RESERVED } else { 0 },
                ty.clone().unwrap_or_default(),
                service,
                note_tags.remove(p.as_str()).unwrap_or_default(),
            );
            index.insert(p.clone(), i);
        }

        let mut edge_list: Vec<(u32, u32)> = Vec::new();
        for (s, d, _kind) in edges_raw {
            let (Some(&si), Some(&di)) = (index.get(s), index.get(d)) else {
                continue;
            };
            if si == di {
                continue;
            }
            edge_list.push((si, di));
        }

        // Ghost nodes for unresolved targets.
        if o.ghosts {
            let mut ghost_ix: HashMap<String, u32> = HashMap::new();
            for (src, raw) in ghost_rows {
                let Some(&si) = index.get(&src) else { continue };
                let key = raw.trim().to_lowercase();
                let gi = *ghost_ix.entry(key).or_insert_with(|| {
                    nodes.push(
                        format!("ghost:{raw}"),
                        raw.clone(),
                        NODE_GHOST,
                        TYPE_GHOST.into(),
                        SERVICE_GHOST.into(),
                        Vec::new(),
                    )
                });
                edge_list.push((si, gi));
            }
        }

        // Tag nodes.
        if o.tags {
            let mut tag_ix: HashMap<String, u32> = HashMap::new();
            for (p, tag) in tag_rows {
                let Some(&si) = index.get(p) else { continue };
                let ti = *tag_ix.entry(tag.clone()).or_insert_with(|| {
                    nodes.push(
                        format!("tag:{tag}"),
                        format!("#{tag}"),
                        NODE_TAG,
                        TYPE_TAG.into(),
                        SERVICE_TAGS.into(),
                        Vec::new(),
                    )
                });
                edge_list.push((si, ti));
            }
        }

        // Local mode: BFS from the focus.
        if o.mode == "local" {
            let focus = o
                .path
                .as_deref()
                .ok_or_else(|| Error::Invalid("local graph requires `path`".into()))?;
            let focus_rel = VaultEngine::check_rel(focus)?;
            let Some(&fi) = index.get(&focus_rel) else {
                return Err(Error::NotFound(format!("note {focus_rel}")));
            };
            let depth = o.depth.clamp(1, 3);
            let mut adj: HashMap<u32, Vec<u32>> = HashMap::new();
            for (a, b) in &edge_list {
                adj.entry(*a).or_default().push(*b);
                adj.entry(*b).or_default().push(*a);
            }
            let mut keep: HashSet<u32> = HashSet::from([fi]);
            let mut frontier = vec![fi];
            for _ in 0..depth {
                let mut next = Vec::new();
                for n in frontier {
                    for m in adj.get(&n).into_iter().flatten() {
                        if keep.insert(*m) {
                            next.push(*m);
                        }
                    }
                }
                frontier = next;
            }
            let remap = nodes.retain(&keep);
            edge_list.retain(|(a, b)| keep.contains(a) && keep.contains(b));
            let edges: Vec<u32> = edge_list
                .iter()
                .flat_map(|(a, b)| [remap[a], remap[b]])
                .collect();
            return Ok(finish_graph(nodes, edges, false, orphans_ok));
        }

        // Full mode: edge budget (degree-prioritized, deterministic).
        let budget = if o.edge_budget == 0 {
            DEFAULT_EDGE_BUDGET
        } else {
            o.edge_budget
        };
        let mut truncated = false;
        if edge_list.len() > budget {
            truncated = true;
            let mut deg: Vec<u32> = vec![0; nodes.len()];
            for (a, b) in &edge_list {
                deg[*a as usize] += 1;
                deg[*b as usize] += 1;
            }
            edge_list.sort_by_key(|(a, b)| std::cmp::Reverse(deg[*a as usize] + deg[*b as usize]));
            edge_list.truncate(budget);
        }
        let edges: Vec<u32> = edge_list.iter().flat_map(|(a, b)| [*a, *b]).collect();
        Ok(finish_graph(nodes, edges, truncated, orphans_ok))
    }
}

/// The node table under construction — parallel arrays kept in lockstep so a
/// single `retain` can prune every attribute at once.
#[derive(Default)]
struct NodeTable {
    paths: Vec<String>,
    titles: Vec<String>,
    flags: Vec<u8>,
    /// Raw frontmatter `type` (`""` = untyped); normalized at wire time.
    type_raw: Vec<String>,
    service: Vec<String>,
    tags: Vec<Vec<String>>,
}

impl NodeTable {
    fn len(&self) -> usize {
        self.paths.len()
    }

    fn push(
        &mut self,
        path: String,
        title: String,
        flags: u8,
        type_raw: String,
        service: String,
        tags: Vec<String>,
    ) -> u32 {
        let i = self.paths.len() as u32;
        self.paths.push(path);
        self.titles.push(title);
        self.flags.push(flags);
        self.type_raw.push(type_raw);
        self.service.push(service);
        self.tags.push(tags);
        i
    }

    /// Keep only `keep` (order-preserving); returns the old → new index map.
    fn retain(&mut self, keep: &HashSet<u32>) -> HashMap<u32, u32> {
        let mut remap = HashMap::with_capacity(keep.len());
        let mut next = 0u32;
        let mut i = 0u32;
        self.paths.retain(|_| {
            let k = keep.contains(&i);
            if k {
                remap.insert(i, next);
                next += 1;
            }
            i += 1;
            k
        });
        self.titles = take_kept(std::mem::take(&mut self.titles), &remap);
        self.flags = take_kept(std::mem::take(&mut self.flags), &remap);
        self.type_raw = take_kept(std::mem::take(&mut self.type_raw), &remap);
        self.service = take_kept(std::mem::take(&mut self.service), &remap);
        self.tags = take_kept(std::mem::take(&mut self.tags), &remap);
        remap
    }
}

fn take_kept<T>(v: Vec<T>, remap: &HashMap<u32, u32>) -> Vec<T> {
    v.into_iter()
        .enumerate()
        .filter(|(i, _)| remap.contains_key(&(*i as u32)))
        .map(|(_, x)| x)
        .collect()
}

/// Intern a per-node string attribute into ids + a label table.
fn intern(values: &[String]) -> (Vec<u16>, Vec<String>) {
    let mut ids: HashMap<&str, u16> = HashMap::new();
    let mut labels: Vec<String> = Vec::new();
    let out = values
        .iter()
        .map(|v| {
            *ids.entry(v.as_str()).or_insert_with(|| {
                labels.push(v.clone());
                (labels.len() - 1) as u16
            })
        })
        .collect();
    (out, labels)
}

/// Intern OKF types case-insensitively, so `Flow` and `flow` land in ONE bucket.
/// The label is the most frequent original casing (ties → lexicographically
/// smallest, keeping the payload deterministic across scans).
fn intern_types(values: &[String]) -> (Vec<u16>, Vec<String>) {
    let mut ids: HashMap<String, u16> = HashMap::new();
    let mut casings: Vec<HashMap<String, usize>> = Vec::new();
    let mut out = Vec::with_capacity(values.len());
    for v in values {
        let display = if v.trim().is_empty() {
            TYPE_UNTYPED
        } else {
            v.trim()
        };
        let id = *ids.entry(display.to_lowercase()).or_insert_with(|| {
            casings.push(HashMap::new());
            (casings.len() - 1) as u16
        });
        *casings[id as usize].entry(display.to_string()).or_default() += 1;
        out.push(id);
    }
    let labels = casings
        .iter()
        .map(|c| {
            c.iter()
                .max_by(|a, b| a.1.cmp(b.1).then_with(|| b.0.cmp(a.0)))
                .map(|(s, _)| s.clone())
                .unwrap_or_default()
        })
        .collect();
    (out, labels)
}

/// Flatten per-node tag lists into CSR: node `i` owns `ids[off[i]..off[i+1]]`.
fn intern_tags(per_node: &[Vec<String>]) -> (Vec<u32>, Vec<u16>, Vec<String>) {
    let mut ix: HashMap<&str, u16> = HashMap::new();
    let mut labels: Vec<String> = Vec::new();
    let mut off: Vec<u32> = Vec::with_capacity(per_node.len() + 1);
    let mut ids: Vec<u16> = Vec::new();
    off.push(0);
    for tags in per_node {
        for t in tags {
            let id = *ix.entry(t.as_str()).or_insert_with(|| {
                labels.push(t.clone());
                (labels.len() - 1) as u16
            });
            ids.push(id);
        }
        off.push(ids.len() as u32);
    }
    (off, ids, labels)
}

/// Drop orphans when asked, then compact the node attributes into id + label
/// tables for the wire.
fn finish_graph(
    mut nodes: NodeTable,
    edges: Vec<u32>,
    truncated: bool,
    orphans_ok: bool,
) -> GraphPayload {
    let edges = if orphans_ok {
        edges
    } else {
        let connected: HashSet<u32> = edges.iter().copied().collect();
        let remap = nodes.retain(&connected);
        edges.iter().map(|e| remap[e]).collect()
    };
    let (types, type_labels) = intern_types(&nodes.type_raw);
    let (services, service_labels) = intern(&nodes.service);
    let (tag_off, tag_ids, tag_labels) = intern_tags(&nodes.tags);
    GraphPayload {
        paths: nodes.paths,
        titles: nodes.titles,
        types,
        type_labels,
        services,
        service_labels,
        tag_off,
        tag_ids,
        tag_labels,
        flags: nodes.flags,
        edges,
        truncated,
    }
}


#[derive(Deserialize)] struct Case {
 name:String, notes:Vec<(String,String,Option<String>,bool)>,
 edges:Vec<(String,String,String)>, tags:Vec<(String,String)>,
 ghosts:Vec<(String,String)>, options:GraphOpts,
}
fn main(){
 let mut input=String::new();io::stdin().read_to_string(&mut input).unwrap();
 let cases:Vec<Case>=serde_json::from_str(&input).unwrap();
 let results:Vec<_>=cases.into_iter().map(|c|{
  let result=assemble_graph(&c.notes,&c.edges,&c.tags,c.ghosts,&c.options);
  match result {Ok(graph)=>json!({"name":c.name,"graph":graph}),Err(Error::Invalid(s))=>json!({"name":c.name,"error":format!("invalid: {s}")}),Err(Error::NotFound(s))=>json!({"name":c.name,"error":format!("not found: {s}")})}
 }).collect();
 println!("{}",serde_json::to_string_pretty(&results).unwrap());
}
