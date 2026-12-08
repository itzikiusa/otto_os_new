import { existsSync, readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { basename, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { readContract } from './contract.mjs';

const packager = dirname(fileURLToPath(import.meta.url));
const destArg = process.argv[2];
if (!destArg || process.argv.length !== 3) throw new Error('Usage: node bootstrap.mjs <plugin repository>/ui');
const target = realpathSync(destArg);
if (target !== resolve(destArg) || basename(target) !== 'ui') throw new Error('The destination must be a real plugin ui directory');
readContract(JSON.parse(readFileSync(join(target, 'plugin.json'), 'utf8')));

const templates = new Map([
  ['build.mjs', 'build.mjs'],
  ['bundle-provenance.mjs', 'bundle-provenance.mjs'],
  ['build.test.mjs', 'templates/build.test.mjs'],
  ['contract.mjs', 'contract.mjs'],
  ['package.json', 'package.json'],
  ['package-lock.json', 'package-lock.json'],
  ['tsconfig.json', 'tsconfig.json'],
  ['.gitignore', '.gitignore'],
]);

const writes = [];
for (const [name, template] of templates) {
  const source = readFileSync(join(packager, template));
  const file = join(target, name);
  if (existsSync(file)) {
    if (realpathSync(file) !== file || !source.equals(readFileSync(file))) throw new Error(`Bootstrap would overwrite an existing file: ${name}`);
  } else {
    writes.push([file, source]);
  }
}
for (const [file, contents] of writes) writeFileSync(file, contents, { flag: 'wx' });
console.log(`${writes.length} package build files installed`);
