import { validateIndexedDBHistories, importIndexedDBHistories, verifyIndexedDBHistories, digestIndexedDBHistories, type IndexedDBHistoriesV1 } from './indexedDB.ts';
import { assertCompletePlan, digestContinuityPlan, type ScalarRecord } from './typedPlan.ts';
import { planSelectedOrdinarySession } from './ordinarySession.ts';

export type BootOutcome = {state: 'ready'; lane: 'browser' | 'native-none' | 'native-committed'} | {state: 'blocked'; reason: string};
type RecordValue = Pick<ScalarRecord, 'storage' | 'key' | 'value'>;
type Invoke = (command: string, args?: object) => Promise<unknown>;
export const TARGET_RECEIPT_KEY = '__otto_continuity_receipt_v1';
const targetReceipt = (status: Record<string, unknown>): string | null => {
  if (!isDigest(status.generation) || !isDigest(status.envelope_sha256) || !isDigest(status.typed_plan_sha256) || typeof status.target_store_id !== 'string' || !/^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(status.target_store_id)) return null;
  if (status.continuity_version !== undefined || status.indexed_db_sha256 !== undefined) {
    if (status.continuity_version !== 2 || !isDigest(status.indexed_db_sha256)) return null;
    return JSON.stringify({version: 2, generation: status.generation, envelope_sha256: status.envelope_sha256, typed_plan_sha256: status.typed_plan_sha256, target_store_id: status.target_store_id, indexed_db_sha256: status.indexed_db_sha256});
  }
  return JSON.stringify({version: 1, generation: status.generation, envelope_sha256: status.envelope_sha256, typed_plan_sha256: status.typed_plan_sha256, target_store_id: status.target_store_id});
};
const digestPattern = /^[a-f0-9]{64}$/;
const isDigest = (value: unknown): value is string => typeof value === 'string' && digestPattern.test(value);
const isObject = (x: unknown): x is Record<string, unknown> => x !== null && typeof x === 'object';
const blocked = (): BootOutcome => ({state: 'blocked', reason: 'continuity_recovery_required'});
async function sha(text: string): Promise<string> {
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('');
}

export async function adoptSelectedContinuity(invoke: Invoke, indexedDBFactory?: IDBFactory, canWrite = true): Promise<BootOutcome> {
  let lease: string | null = null;
  let retainOnFailure = false;
  let indexedDBMayHaveWritten = false;
  const inserted: Array<{key: string; value: string}> = [];
  let storage: Storage | null = null;
  const held = async () => {
    const result = await invoke('continuity_assert', {lease});
    if (!isObject(result) || result.held !== true) throw new Error('fence_not_held');
  };
  try {
    const status = await invoke('continuity_status');
    if (!isObject(status)) return blocked();
    if (status.state === 'none') return {state: 'ready', lane: 'native-none'};
    if (status.state === 'committed') {
      const expected = targetReceipt(status);
      if (expected === null || globalThis.localStorage.getItem(TARGET_RECEIPT_KEY) !== expected) return blocked();
      // This necessary target-origin receipt gate does not promise WK atomic
      // disk flush. Never replay/compare old preferences after legitimate edits.
      return {state: 'ready', lane: 'native-committed'};
    }
    // Secondary documents share the selected store but never acquire the
    // main document's import lease, even if the host reports a pending phase.
    if (!canWrite) return blocked();
    if (!['pending', 'data_ready'].includes(String(status.state)) || !isDigest(status.generation) || !isDigest(status.envelope_sha256) || !isDigest(status.typed_plan_sha256)) return blocked();
    const resuming = status.state === 'data_ready';
    if (resuming) {
      const expected = targetReceipt(status);
      if (expected === null || globalThis.localStorage.getItem(TARGET_RECEIPT_KEY) !== expected) return blocked();
      retainOnFailure = true;
    }
    const begun = await invoke('continuity_begin');
    if (!isObject(begun) || typeof begun.lease !== 'string' || begun.lease.length < 32) return blocked();
    lease = begun.lease;
    const expectedReceipt = targetReceipt(status);
    if (expectedReceipt === null || begun.target_store_id !== status.target_store_id || targetReceipt(begun) !== expectedReceipt) throw new Error('target_store_identity_missing');
    if (begun.generation !== status.generation || begun.envelope_sha256 !== status.envelope_sha256 || begun.typed_plan_sha256 !== status.typed_plan_sha256) throw new Error('selected_generation_mismatch');
    if (resuming) {
      if (begun.state !== 'data_ready') throw new Error('data_ready_phase_changed');
      // The old archive is intentionally neither fetched nor replayed. Backend
      // activation owns the retained NEW database and actual child/peer proof.
      const result = await invoke('continuity_commit', {lease, readback_digest: begun.typed_plan_sha256});
      if (!isObject(result) || result.state !== 'committed' || result.generation !== begun.generation || result.envelope_sha256 !== begun.envelope_sha256 || result.typed_plan_sha256 !== begun.typed_plan_sha256 || result.target_store_id !== begun.target_store_id || targetReceipt(result) !== expectedReceipt) throw new Error('activation_not_confirmed');
      lease = null;
      return {state: 'ready', lane: 'native-committed'};
    }
    if (begun.state !== 'pending' || typeof begun.envelope_json !== 'string' || await sha(begun.envelope_json) !== begun.envelope_sha256 || !isObject(begun.authority)) throw new Error('selected_envelope_mismatch');
    const envelope = JSON.parse(begun.envelope_json);
    const plan = await planSelectedOrdinarySession(envelope, begun.authority as never, begun);
    assertCompletePlan(plan);
    const records: RecordValue[] = plan.records;
    if (records.some(r => r.storage !== 'localStorage')) throw new Error('live_window_capture_required');
    let indexedDBPayload: IndexedDBHistoriesV1 | null = null;
    let indexedDBDigest: string | undefined;
    if (plan.indexed_db !== undefined) {
      if (begun.continuity_version !== 2 || plan.indexed_db.snapshot_sha256 !== begun.indexed_db_sha256) throw new Error('indexed_db_binding_conflict');
      indexedDBPayload = validateIndexedDBHistories(JSON.parse(plan.indexed_db.snapshot_json));
      if (JSON.stringify(indexedDBPayload) !== plan.indexed_db.snapshot_json) throw new Error('indexed_db_canonical_conflict');
      indexedDBDigest = await digestIndexedDBHistories(indexedDBPayload);
      if (indexedDBDigest !== plan.indexed_db.snapshot_sha256) throw new Error('indexed_db_digest_conflict');
    } else if (begun.continuity_version !== undefined || begun.indexed_db_sha256 !== undefined) throw new Error('indexed_db_snapshot_required');
    if (await digestContinuityPlan(records, begun.generation as string, indexedDBDigest) !== begun.typed_plan_sha256) throw new Error('resolved_plan_mismatch');
    await held();
    storage = globalThis.localStorage;
    // Check the reserved TARGET receipt and every destination before insertion.
    const priorReceipt = storage.getItem(TARGET_RECEIPT_KEY);
    if (priorReceipt !== null && priorReceipt !== expectedReceipt) throw new Error('target_receipt_conflict');
    // Missing source isolation is the original consumer's default OFF. Do not
    // synthesize a stored preference; refuse an incompatible target under the
    // same host lease before any insertion or target receipt write.
    if (records.some(r => r.key === 'otto_client_id') && !records.some(r => r.key === 'otto_session_isolation')) {
      await held();
      const isolation = storage.getItem('otto_session_isolation');
      if (isolation !== null && isolation !== '0') throw new Error('destination_conflict');
    }
    // Check every destination BEFORE inserting any record.
    for (const record of records) {
      await held();
      const before = storage.getItem(record.key);
      if (before !== null && before !== record.value) throw new Error('destination_conflict');
    }
    if (indexedDBPayload !== null) {
      // Across two product databases there is no shared transaction. Once an
      // import might have committed, retain its data on error and tell the host
      // rollback is incomplete; never report a clean scalar-only rollback.
      indexedDBMayHaveWritten = true;
      await importIndexedDBHistories(indexedDBPayload, held, indexedDBFactory);
      await verifyIndexedDBHistories(indexedDBPayload, held, indexedDBFactory);
      await held();
    }
    for (const record of records) {
      await held();
      if (storage.getItem(record.key) === null) {
        // Include the insertion BEFORE setItem: a throw after mutation must
        // still participate in guarded rollback.
        inserted.push({key: record.key, value: record.value});
        storage.setItem(record.key, record.value);
      }
      await held();
      if (storage.getItem(record.key) !== record.value) throw new Error('readback_mismatch');
    }
    const readback: RecordValue[] = [];
    for (const record of records) {
      await held();
      const value = storage.getItem(record.key);
      if (value !== record.value) throw new Error('readback_mismatch');
      readback.push({storage: record.storage, key: record.key, value});
    }
    if (indexedDBPayload !== null) {
      await verifyIndexedDBHistories(indexedDBPayload, held, indexedDBFactory);
      await held();
    }
    const readbackDigest = await digestContinuityPlan(readback, begun.generation as string, indexedDBDigest);
    await held();
    if (storage.getItem(TARGET_RECEIPT_KEY) === null) {
      inserted.push({key: TARGET_RECEIPT_KEY, value: expectedReceipt});
      storage.setItem(TARGET_RECEIPT_KEY, expectedReceipt);
    }
    await held();
    if (storage.getItem(TARGET_RECEIPT_KEY) !== expectedReceipt) throw new Error('target_receipt_readback_failed');
    await held();
    const receiptDigest = await sha(expectedReceipt);
    // Set BEFORE sending: a durable DATA_READY acknowledgement may be lost.
    // Once attempted, never guess that rollback/reimport is safe.
    retainOnFailure = true;
    const dataReady = await invoke('continuity_data_ready', {lease, readback_digest: readbackDigest, receipt_digest: receiptDigest});
    if (!isObject(dataReady) || dataReady.state !== 'data_ready' || dataReady.generation !== begun.generation || dataReady.envelope_sha256 !== begun.envelope_sha256 || dataReady.typed_plan_sha256 !== begun.typed_plan_sha256 || dataReady.target_store_id !== begun.target_store_id || targetReceipt(dataReady) !== expectedReceipt) throw new Error('data_ready_not_confirmed');
    const result = await invoke('continuity_commit', {lease, readback_digest: readbackDigest});
    if (!isObject(result) || result.state !== 'committed' || result.generation !== begun.generation || result.envelope_sha256 !== begun.envelope_sha256 || result.target_store_id !== begun.target_store_id || result.typed_plan_sha256 !== begun.typed_plan_sha256 || targetReceipt(result) !== expectedReceipt) throw new Error('commit_not_confirmed');
    lease = null;
    return {state: 'ready', lane: 'native-committed'};
  } catch {
    if (lease !== null && !retainOnFailure) {
      if (indexedDBMayHaveWritten) {
        try { await invoke('continuity_abort', {lease, rollback_complete: false}); } catch { /* Preserve partial data; no adoption is granted. */ }
        return blocked();
      }
      let rollbackComplete = true;
      for (const record of inserted.reverse()) {
        try {
          await held();
          if (!storage) throw new Error('storage_unavailable');
          const current = storage.getItem(record.key);
          if (current === null) continue;
          if (current !== record.value) { rollbackComplete = false; continue; }
          storage.removeItem(record.key);
          if (storage.getItem(record.key) !== null) rollbackComplete = false;
        } catch { rollbackComplete = false; }
      }
      try { await invoke('continuity_abort', {lease, rollback_complete: rollbackComplete}); } catch { /* Host keeps the generation blocked. */ }
    }
    return blocked();
  }
}

let pendingElement: HTMLElement | null = null;
export function renderContinuityPending(): void {
  const target = document.getElementById('app');
  if (!target) return;
  const section = document.createElement('section');
  section.setAttribute('role', 'status');
  section.setAttribute('aria-live', 'polite');
  section.setAttribute('aria-busy', 'true');
  const title = document.createElement('h1');
  title.textContent = 'Opening Otto';
  const detail = document.createElement('p');
  detail.textContent = 'Preparing your saved state.';
  section.append(title, detail);
  target.replaceChildren(section);
  pendingElement = section;
}
export function prepareContinuityApplication(): void {
  // Cosmetic repaint only. This event grants no import or native authority.
  window.dispatchEvent(new Event('otto-continuity-appearance-ready'));
  pendingElement?.remove();
  pendingElement = null;
}

export function renderContinuityRecovery(outcome: BootOutcome): void {
  if (outcome.state !== 'blocked') return;
  const target = document.getElementById('app');
  if (!target) return;
  const section = document.createElement('section');
  section.setAttribute('role', 'alert');
  section.setAttribute('aria-label', 'State recovery required');
  const title = document.createElement('h1');
  title.textContent = 'State recovery required';
  const detail = document.createElement('p');
  detail.textContent = 'Your saved state is preserved. Otto could not safely finish adopting it. Resolve the recovery report before opening this profile.';
  section.append(title, detail);
  target.replaceChildren(section);
  pendingElement = null;
}
