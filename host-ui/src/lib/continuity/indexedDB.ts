// Standalone continuity IndexedDB codec for the native macOS WKWebView
// exporter (`cmd/desktop/native_export_darwin.m`) and Go adoption verifier
// (`internal/adoption/indexeddb.go`).
//
// Keep this file 100% self-contained with zero imports outside
// `ui/src/lib/continuity/` so `continuity-export/manifest.json`'s closed
// two-file `source_sha256` provenance covers every byte of emitted code.
//
// Only the two actual first-party schemas are transported. The browser engine
// decodes structured clone; no SQLite/structured-clone bytes are parsed here.

export interface EditorRow16 {
  key16: number[];
  text16: number[];
  scrollTop: number;
  at: number;
}

export interface ClipRow16 {
  text16: number[];
  source16: number[];
  at: number;
  pinned: boolean;
}

export interface IndexedDBHistoriesV1 {
  version: 1;
  editor: null | { version: number; rows: EditorRow16[] };
  clip: null | { version: 1; entries: null | ClipRow16[] };
}

interface Row {
  key: string;
  value: unknown;
}

const EDITOR_DB = 'otto-editor-history';
const CLIP_DB = 'otto-clip-history';
const DIGEST_PREFIX = 'otto-continuity-indexeddb-v1\0';

function fail(): never {
  throw new Error('indexeddb_continuity_invalid');
}

const isPlainObject = (v: unknown): v is Record<string, unknown> =>
  v !== null && typeof v === 'object' && !Array.isArray(v);

function assertExactFields(v: unknown, keys: string[]): asserts v is Record<string, unknown> {
  if (
    !isPlainObject(v)
    || Object.keys(v).length !== keys.length
    || keys.some((k) => !Object.hasOwn(v, k))
  ) {
    fail();
  }
}

function assertDenseArray(v: unknown): unknown[] {
  if (!Array.isArray(v)) fail();
  for (let i = 0; i < v.length; i++) {
    if (!Object.hasOwn(v, i)) fail();
  }
  return v;
}

function assertFiniteNumber(v: unknown): number {
  if (typeof v !== 'number' || !Number.isFinite(v)) fail();
  return v;
}

function assertVersion(v: unknown): number {
  if (typeof v !== 'number' || !Number.isSafeInteger(v) || v < 1) fail();
  return v;
}

function toUtf16Units(s: string): number[] {
  return Array.from({ length: s.length }, (_, i) => s.charCodeAt(i));
}

function fromUtf16Units(v: unknown): string {
  if (!Array.isArray(v)) fail();
  for (let i = 0; i < v.length; i++) {
    const x = v[i];
    if (!Object.hasOwn(v, i) || typeof x !== 'number' || !Number.isInteger(x) || x < 0 || x > 65535) {
      fail();
    }
  }
  let out = '';
  for (let i = 0; i < v.length; i += 8192) {
    out += String.fromCharCode(...(v.slice(i, i + 8192) as number[]));
  }
  return out;
}

function validateEditorValue(v: unknown): { text: string; scrollTop: number; at: number } {
  assertExactFields(v, ['text', 'scrollTop', 'at']);
  if (typeof v.text !== 'string') fail();
  let parsed: unknown;
  try {
    parsed = JSON.parse(v.text);
  } catch {
    fail();
  }
  if (!isPlainObject(parsed) || typeof parsed.doc !== 'string') fail();
  return {
    text: v.text,
    scrollTop: assertFiniteNumber(v.scrollTop),
    at: assertFiniteNumber(v.at),
  };
}

function validateClipValue(v: unknown): {
  text: string;
  source: string;
  at: number;
  pinned: boolean;
} {
  assertExactFields(v, ['text', 'source', 'at', 'pinned']);
  if (typeof v.text !== 'string' || typeof v.source !== 'string' || typeof v.pinned !== 'boolean') {
    fail();
  }
  return {
    text: v.text,
    source: v.source,
    at: assertFiniteNumber(v.at),
    pinned: v.pinned,
  };
}

/**
 * Returns a new normalized wire object. UTF-16 code-unit arrays preserve
 * unpaired surrogates through native JSON; `text` is parsed ONLY because its
 * source writer explicitly JSON.stringify()s CodeMirror state before storing
 * this field.
 */
export function validateIndexedDBHistories(raw: unknown): IndexedDBHistoriesV1 {
  assertExactFields(raw, ['version', 'editor', 'clip']);
  if (raw.version !== 1) fail();

  const result: IndexedDBHistoriesV1 = { version: 1, editor: null, clip: null };

  if (raw.editor !== null) {
    assertExactFields(raw.editor, ['version', 'rows']);
    const ver = assertVersion(raw.editor.version);
    const seen = new Set<string>();
    const rows = assertDenseArray(raw.editor.rows).map((r: unknown): EditorRow16 => {
      assertExactFields(r, ['key16', 'text16', 'scrollTop', 'at']);
      const key = fromUtf16Units(r.key16);
      if (seen.has(key)) fail();
      seen.add(key);
      const value = validateEditorValue({
        text: fromUtf16Units(r.text16),
        scrollTop: r.scrollTop,
        at: r.at,
      });
      return {
        key16: toUtf16Units(key),
        text16: toUtf16Units(value.text),
        scrollTop: value.scrollTop,
        at: value.at,
      };
    });
    rows.sort((a, b) => {
      const x = fromUtf16Units(a.key16);
      const y = fromUtf16Units(b.key16);
      return x < y ? -1 : x > y ? 1 : 0;
    });
    result.editor = { version: ver, rows };
  }

  if (raw.clip !== null) {
    assertExactFields(raw.clip, ['version', 'entries']);
    if (raw.clip.version !== 1 || (raw.clip.entries !== null && !Array.isArray(raw.clip.entries))) {
      fail();
    }
    const entries = raw.clip.entries === null
      ? null
      : assertDenseArray(raw.clip.entries).map((r: unknown): ClipRow16 => {
          assertExactFields(r, ['text16', 'source16', 'at', 'pinned']);
          const v = validateClipValue({
            text: fromUtf16Units(r.text16),
            source: fromUtf16Units(r.source16),
            at: r.at,
            pinned: r.pinned,
          });
          return {
            text16: toUtf16Units(v.text),
            source16: toUtf16Units(v.source),
            at: v.at,
            pinned: v.pinned,
          };
        });
    result.clip = { version: 1, entries };
  }

  return result;
}

/**
 * Serializes validated histories to canonical 7-bit ASCII JSON matching
 * `native_export_darwin.m` (`NSASCIIStringEncoding`) and Go
 * `internal/adoption/indexeddb.go`.
 */
export function canonicalIndexedDBSnapshotJSON(raw: unknown): string {
  const json = JSON.stringify(validateIndexedDBHistories(raw));
  for (let i = 0; i < json.length; i++) {
    if (json.charCodeAt(i) >= 128) fail();
  }
  return json;
}

/**
 * Native counterpart hashes UTF-8 of exactly this canonical ASCII JSON
 * (all transported strings are numeric UTF-16 arrays) with the versioned
 * `otto-continuity-indexeddb-v1\0` prefix.
 */
export async function digestIndexedDBHistories(raw: unknown): Promise<string> {
  const bytes = new TextEncoder().encode(DIGEST_PREFIX + canonicalIndexedDBSnapshotJSON(raw));
  return Array.from(
    new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)),
    (x) => x.toString(16).padStart(2, '0'),
  ).join('');
}

async function inventory(factory: IDBFactory): Promise<Map<string, number>> {
  if (typeof factory?.databases !== 'function') {
    throw new Error('indexeddb_inventory_unavailable');
  }
  const out = new Map<string, number>();
  for (const d of await factory.databases()) {
    if (d.name === EDITOR_DB || d.name === CLIP_DB) {
      if (out.has(d.name)) fail();
      out.set(d.name, assertVersion(d.version));
    }
  }
  return out;
}

function openReadonly(
  factory: IDBFactory,
  name: string,
  store: string,
  ver: number,
): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    let settled = false;
    const req = factory.open(name, ver);
    const refuse = () => {
      if (!settled) {
        settled = true;
        reject(new Error('indexeddb_open_failed'));
      }
    };
    req.onblocked = refuse;
    req.onerror = refuse;
    // Readonly exporter never creates or upgrades databases.
    req.onupgradeneeded = () => {
      req.transaction?.abort();
    };
    req.onsuccess = () => {
      const db = req.result;
      if (settled) {
        db.close();
        return;
      }
      try {
        if (
          db.version !== ver
          || db.objectStoreNames.length !== 1
          || !db.objectStoreNames.contains(store)
        ) {
          fail();
        }
        const tx = db.transaction(store, 'readonly');
        const os = tx.objectStore(store);
        if (os.keyPath !== null || os.autoIncrement || os.indexNames.length !== 0) {
          fail();
        }
      } catch {
        db.close();
        refuse();
        return;
      }
      settled = true;
      db.onversionchange = () => db.close();
      resolve(db);
    };
  });
}

function readAllRows(db: IDBDatabase, store: string): Promise<Row[]> {
  return new Promise((resolve, reject) => {
    const rows: Row[] = [];
    const tx = db.transaction(store, 'readonly');
    const req = tx.objectStore(store).openCursor();
    req.onsuccess = () => {
      const c = req.result;
      if (c) {
        if (typeof c.key !== 'string') {
          tx.abort();
          return;
        }
        rows.push({ key: c.key, value: c.value });
        c.continue();
      }
    };
    tx.oncomplete = () => resolve(rows);
    tx.onerror = tx.onabort = () => reject(new Error('indexeddb_read_failed'));
  });
}

function encodeHistories(
  editor: null | { version: number; rows: Row[] },
  clip: null | { rows: Row[] },
): IndexedDBHistoriesV1 {
  const e = editor === null
    ? null
    : {
        version: editor.version,
        rows: editor.rows.map((r) => {
          const v = validateEditorValue(r.value);
          return {
            key16: toUtf16Units(r.key),
            text16: toUtf16Units(v.text),
            scrollTop: v.scrollTop,
            at: v.at,
          };
        }),
      };

  let c: IndexedDBHistoriesV1['clip'] = null;
  if (clip !== null) {
    if (clip.rows.length > 1 || (clip.rows.length === 1 && clip.rows[0].key !== 'entries')) {
      fail();
    }
    const value = clip.rows.length ? clip.rows[0].value : null;
    if (clip.rows.length && !Array.isArray(value)) fail();
    c = {
      version: 1,
      entries: value === null
        ? null
        : assertDenseArray(value).map((r) => {
            const v = validateClipValue(r);
            return {
              text16: toUtf16Units(v.text),
              source16: toUtf16Units(v.source),
              at: v.at,
              pinned: v.pinned,
            };
          }),
    };
  }

  return validateIndexedDBHistories({ version: 1, editor: e, clip: c });
}

/**
 * Readonly exporter: does not import editor-history/clipHistory modules,
 * hydrate/prune, run live parkers, enable clipboard recording or create absent
 * DBs. The source owner must separately freeze/flush live writers for a
 * coherent cut.
 */
export async function captureIndexedDBHistories(
  factory: IDBFactory = globalThis.indexedDB,
): Promise<IndexedDBHistoriesV1> {
  const names = await inventory(factory);
  let editor: null | { version: number; rows: Row[] } = null;
  let clip: null | { rows: Row[] } = null;

  for (const [name, store] of [
    [EDITOR_DB, 'docs'],
    [CLIP_DB, 'ring'],
  ] as const) {
    const ver = names.get(name);
    if (ver === undefined) continue;
    if (name === CLIP_DB && ver !== 1) fail();
    const db = await openReadonly(factory, name, store, ver);
    try {
      const rows = await readAllRows(db, store);
      if (name === EDITOR_DB) {
        editor = { version: ver, rows };
      } else {
        clip = { rows };
      }
    } finally {
      db.close();
    }
  }

  return encodeHistories(editor, clip);
}
