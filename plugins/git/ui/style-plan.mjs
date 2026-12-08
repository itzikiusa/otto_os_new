const code = (output) => output.filter((item) => item.type === 'chunk');
const hrefs = (chunk) => [...(chunk.viteMetadata?.importedCss ?? [])];

/** Compare the same emitted JavaScript graph even if CSS splitting changes chunk hashes. */
function equivalentGraphs(aggregate, split) {
  const key = ({ name, moduleIds, exports }) => JSON.stringify([name, moduleIds, exports]);
  const describe = (chunks) => {
    const byFile = new Map(chunks.map((chunk) => [chunk.fileName, key(chunk)]));
    const graph = new Map(chunks.map((chunk) => [key(chunk),
      JSON.stringify([chunk.isEntry, chunk.imports.map((id) => byFile.get(id) ?? id),
        chunk.dynamicImports.map((id) => byFile.get(id) ?? id)])]));
    if (graph.size !== chunks.length) throw new Error('Git CSS plan has an ambiguous JavaScript chunk identity');
    return graph;
  };
  const left = describe(code(aggregate));
  const right = describe(code(split));
  if (left.size !== right.size || [...left].some(([file, links]) => right.get(file) !== links)) {
    throw new Error('Git CSS splitting changed the emitted JavaScript dependency graph');
  }
}

/** A structural correspondence key. Output CSS always uses the untouched aggregate nodes. */
function key(node) {
  const structure = [node.type, node.selector, node.name, node.params];
  const children = [];
  let declarations = [];
  const flush = () => {
    if (declarations.length) children.push(declarations.sort());
    declarations = [];
  };
  for (const child of node.nodes ?? []) {
    if (child.type === 'comment') continue;
    if (child.type === 'decl') declarations.push(JSON.stringify([child.prop, child.value, child.important]));
    else {
      flush();
      children.push(key(child));
    }
  }
  flush();
  return JSON.stringify([structure, children]);
}

export function makeGitStylePlan(aggregate, split, fullCss, parse) {
  equivalentGraphs(aggregate, split);
  const chunks = code(split);
  const files = new Map(split.map((item) => [item.fileName, item]));
  const ordered = new Set();
  const seen = new Set();
  const late = new Set();

  // Follow the same entry / static / deferred order as Vite's full CSS collector.
  function collect(file) {
    const chunk = files.get(file);
    if (chunk?.type !== 'chunk' || seen.has(file)) return;
    seen.add(file);
    for (const dependency of chunk.imports) collect(dependency);
    for (const dependency of chunk.dynamicImports) late.add(dependency);
    for (const style of hrefs(chunk)) ordered.add(style);
  }

  for (const chunk of chunks) if (chunk.isEntry) collect(chunk.fileName);
  for (const file of late) collect(file);
  if (split.some((item) => item.type === 'asset' && item.fileName.endsWith('.css') && !ordered.has(item.fileName))) {
    throw new Error('Git CSS plan cannot account for a stylesheet');
  }

  const nodes = (text) => parse(String(text)).nodes.filter((node) => node.type !== 'comment');
  const original = nodes(fullCss);
  // Global at-rule statements such as @import and @layer have effects outside
  // their owning stylesheet. Require an explicit plan if Git introduces one.
  if (original.some((node) => node.type === 'atrule' && !node.nodes)) {
    throw new Error('Git CSS plan cannot partition a global stylesheet statement');
  }
  const partitions = new Map();
  let cursor = 0;
  for (const style of ordered) {
    const stylesheet = files.get(style);
    if (stylesheet?.type !== 'asset') throw new Error('Missing Git CSS asset: ' + style);
    partitions.set(style, nodes(stylesheet.source).map((node) => {
      const aggregateRule = original[cursor++];
      if (!aggregateRule || key(aggregateRule) !== key(node)) {
        throw new Error('Git stylesheet does not match the original cascade at ' + style + ', rule ' + cursor);
      }
      return aggregateRule.toString();
    }));
  }
  if (cursor !== original.length) throw new Error('Git CSS plan omits rules from the original stylesheet');

  function reachableCss(file, visited = new Set(), styles = new Set()) {
    const chunk = files.get(file);
    if (chunk?.type !== 'chunk' || visited.has(file)) return styles;
    visited.add(file);
    for (const css of hrefs(chunk)) styles.add(css);
    for (const dependency of [...chunk.imports, ...chunk.dynamicImports]) reachableCss(dependency, visited, styles);
    return styles;
  }

  const push = reachableCss('git-push.mjs');
  const pr = reachableCss('create-pr.mjs');
  const commit = reachableCss('commit-card.mjs');
  if (push.size || !pr.size || ![...pr].every((file) => commit.has(file)) || commit.size >= ordered.size) {
    throw new Error('Git actions no longer have nested CSS coverage');
  }

  const select = (styles) => [...partitions].flatMap(([file, rules]) => styles.has(file) ? rules : []).join('\n') + '\n';
  const sheets = new Map([['git-create-pr.css', select(pr)], ['git-commit-card.css', select(commit)]]);
  return {
    sheets,
    stylePlan: {
      levels: [...sheets.keys()],
      entries: { 'git-push.mjs': 0, 'create-pr.mjs': 1, 'commit-card.mjs': 2 },
    },
  };
}
