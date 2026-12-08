import {
  canonicalIndexedDBSnapshotJSON,
  captureIndexedDBHistories,
  digestIndexedDBHistories,
  validateIndexedDBHistories,
  type IndexedDBHistoriesV1,
} from './indexedDB.ts';

export interface NativeIndexedDBSnapshotWireV1 {
  version: 1;
  snapshot_json: string;
}

/**
 * Entrypoint imported by `cmd/desktop/native_export_darwin.m` via:
 *   `const m = await import(moduleURL); return await m.captureNativeIndexedDBSnapshot();`
 *
 * Returns an exact two-key `{ version: 1, snapshot_json }` object whose
 * canonical ASCII JSON matches `internal/adoption/indexeddb.go` byte-for-byte.
 */
export async function captureNativeIndexedDBSnapshot(
  factory: IDBFactory = globalThis.indexedDB,
): Promise<NativeIndexedDBSnapshotWireV1> {
  const snapshot: IndexedDBHistoriesV1 = await captureIndexedDBHistories(factory);
  const snapshot_json = canonicalIndexedDBSnapshotJSON(snapshot);
  return { version: 1, snapshot_json };
}

export {
  canonicalIndexedDBSnapshotJSON,
  captureIndexedDBHistories,
  digestIndexedDBHistories,
  validateIndexedDBHistories,
};
