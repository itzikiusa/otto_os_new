# Shared Proof migration

Pinned source 1f2ef5417569cd885d4768c34f10deca770c4b6d, exact hashes/source test
names in source-tests.json. Initial scope is concrete service for Review and
Automation, then remaining real feature surfaces. No successful no-op gate,
agent assertion of passed status or generic CRUD/proxy substitutes.

1. Source domain enums/models, intrinsic recognized-test/current-tree identity
   derivation, risk/badge/policy/done checklist; unchanged source cases first.
2. Real SQLite pack/artifact repository using existing state migrations, atomic
   ensure/upsert, content redaction/UTF8 cap/hash, metadata-only recompute and
   actual existing typed ProofPackUpdated bus event; private SQLite tests first.
3. Repository listing/keysets/archive/unarchive/waive/repo links, snapshots,
   media content-addressed storage/GC and source evidence status mappers.
4. PR consistency/report/snapshot derivation and artifact evidence capture;
   permissions/route surfaces remain mapped explicitly. External commands,
   actual agents/Git/native are coordinator-only; no default live-profile work.

Concrete source-shaped Service constructor requires existing state.Store and
actual events.Bus, owns neither. Internal Gate has source trusted-host ensure
semantics; HTTP auth/share/workspace permission gates stay at host routes and
must be implemented before exposing those routes. No fake authorization callback.
Gate keys(kind,itemID) globally as source SQLite unique constraint does, not
extra workspace-filter guesses. Auto evidence upserts(pack,kind,title), reruns
replace failed evidence; source redaction+2MiB cap+stored content SHA applied
once. Recompute serializes per pack, derives actual rows and strengthens only
with real repos.proof_config_json, persists status/risk/done then emits count+
badges. A log-only ScheduledTask pack remains Partial for code-change policy.

Full core file2338/state1618/server1231 lines is not automatically covered by
initial service. Inventory statuses remain unmapped until actual references+
verification; latest passed private cases are documented in PARITY.md. No
production agent/Git/native execution or Rust compile by this worker.
