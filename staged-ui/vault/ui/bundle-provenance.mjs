import { createHash } from 'node:crypto';
import { relative, sep } from 'node:path';

export const provenanceFile = 'bundle-provenance.json';
const generatedIds = new Set(['rolldown/runtime.js', 'vite/preload-helper.js', 'vite/modulepreload-polyfill.js']);
const virtualAsset = '\0otto-packager-asset:';
const script = /\.(?:mjs|js)$/;
const sha256 = (value) => createHash('sha256').update(value).digest('hex');

/** Capture the modules Rolldown emitted without changing its bundle. */
export function bundleProvenance(plugin, source, inputs, chunks, files, sharedInputs = []) {
  const inventory = new Map();
  const shared = new Set(sharedInputs);
  for (const chunk of chunks) {
    if (chunk.type !== 'chunk') continue;
    if (inventory.has(chunk.fileName)) throw new Error('Duplicate provenance chunk: ' + chunk.fileName);
    const owned = new Set();
    const workerShared = new Set();
    const npm = new Set();
    const generated = new Set();
    for (const id of chunk.moduleIds) {
      const path = id.split('?')[0];
      if (path.startsWith('\0') && generatedIds.has(path.slice(1))) {
        generated.add(path.slice(1));
        continue;
      }
      const inner = path.startsWith(virtualAsset)
        ? 'otto-assets/' + Buffer.from(path.slice(virtualAsset.length), 'base64url').toString('utf8').split('?')[0]
        : relative(source, path).split(sep).join('/');
      if (inputs.has(inner)) {
        (shared.has(inner) ? workerShared : owned).add(inner);
        continue;
      }
      const normalized = path.replaceAll('\\', '/');
      const npmIndex = normalized.lastIndexOf('/node_modules/');
      if (npmIndex >= 0) {
        npm.add(normalized.slice(npmIndex + 1));
        continue;
      }
      throw new Error('Unclassified emitted module in ' + chunk.fileName + ': ' + id);
    }
    inventory.set(chunk.fileName, {
      sha256: sha256(chunk.code),
      owned: [...owned].sort(),
      shared: [...workerShared].sort(),
      npm: [...npm].sort(),
      generated: [...generated].sort(),
    });
  }
  for (const [file, content] of files) {
    if (script.test(file) && inventory.get(file)?.sha256 !== sha256(content)) {
      throw new Error('Missing provenance for emitted JS asset: ' + file);
    }
  }
  return { schema: 1, plugin, chunks: Object.fromEntries([...inventory].sort(([left], [right]) => left < right ? -1 : left > right ? 1 : 0)) };
}
