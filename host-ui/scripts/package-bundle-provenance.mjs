const receiptFile = 'bundle-provenance.json';
const jsAsset = /\.(?:mjs|js)$/;
const digest = /^[a-f0-9]{64}$/;
const sourcePath = /^(?:[A-Za-z0-9_][A-Za-z0-9_.-]*\/)*[A-Za-z0-9_][A-Za-z0-9_.-]*$/;
const npmPath = /^node_modules\/(?:@[a-z0-9_.-]+\/)?[a-z0-9_.-]+\/(?:[A-Za-z0-9_][A-Za-z0-9_.-]*\/)*[A-Za-z0-9_][A-Za-z0-9_.-]*$/;
const generatedIds = new Set(['rolldown/runtime.js', 'vite/preload-helper.js', 'vite/modulepreload-polyfill.js']);

function listMatches(list, accepts) {
  return Array.isArray(list) && list.every((id, index) =>
    typeof id === 'string' && accepts(id) && (!index || list[index - 1] < id));
}

function check(condition, error) {
  if (!condition) throw new Error(error);
}

/** The caller has already verified every asset against the selected manifest. */
export function packageBundleProvenance(pkg, assets) {
  if (!assets.has(receiptFile)) return;
  const p = JSON.parse(assets.get(receiptFile).toString('utf8'));
  check(p?.schema === 1 && p.plugin === pkg.plugin && p.chunks && typeof p.chunks === 'object'
    && !Array.isArray(p.chunks), 'invalid emitted module provenance for ' + pkg.plugin);
  const scripts = Object.keys(pkg.assets).filter((file) => jsAsset.test(file));
  check(Object.keys(p.chunks).length === scripts.length && scripts.every((file) => Object.hasOwn(p.chunks, file)),
    'incomplete emitted JS inventory for ' + pkg.plugin);
  const ownSource = (path) => sourcePath.test(path) && Object.hasOwn(pkg.source.inputs, path)
    && digest.test(pkg.source.inputs[path]) && !pkg.source.sharedWorkerInputs?.includes(path);
  const sharedSource = (path) => sourcePath.test(path) && Object.hasOwn(pkg.source.inputs, path)
    && digest.test(pkg.source.inputs[path]) && pkg.source.sharedWorkerInputs?.includes(path);
  const code = new Map();
  for (const [file, row] of Object.entries(p.chunks)) {
    check(row?.sha256 === pkg.assets[file], 'emitted JS provenance digest mismatch for ' + pkg.plugin + '/' + file);
    check(listMatches(row.owned, ownSource) && listMatches(row.shared, sharedSource)
      && listMatches(row.npm, (id) => npmPath.test(id) && !id.split('/').some((part) => ['.', '..'].includes(part)))
      && listMatches(row.generated, (id) => generatedIds.has(id)), 'invalid module origins for ' + pkg.plugin + '/' + file);
    code.set(file, [...row.owned.map((path) => 'src/' + path), ...row.shared.map((path) => 'src/' + path), ...row.npm]);
  }
  return code;
}
