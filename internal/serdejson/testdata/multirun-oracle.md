# Multi-run Serde oracle

This is a standalone synthetic JSON deserialization probe. It links Serde only;
it does not build or invoke Otto, authorize requests, plan runs, or touch a profile.
The declarations in `oracle/src/main.rs` are copied verbatim from the read-only
source's MultiRunSpec, StartMultiRunReq, MultiRunTarget, MultiRunParam, ClusterMode,
and VarType. The core Id alias is String. Exact source slices, dependency versions,
commands and SHA-256 hashes are recorded in `multirun-oracle.provenance.json`.

The source Cargo.lock and oracle use serde 1.0.229, serde_json 1.0.151, and
serde_path_to_error 0.1.20. `decode` captures the path-aware HTTP deserializer
behavior; schemas ending in Plain independently call serde_json::from_slice.

The offline build succeeded, followed by all 628 oracle requests (157 raw bodies,
each evaluated under both schemas and both deserializers). Results: 180 accepted,
400 data errors, 26 syntax errors, 22 EOF errors. Errors are expected outputs,
not failed fixture runs. Raw bytes and exact values/errors/paths/line/column are
in `multirun-oracle.json`; the JSONL inputs and outputs are also preserved.

Observed source distinctions:

- MultiRunSpec accepts a struct sequence with seven positions; StartMultiRunReq,
  because of flatten, rejects a root sequence at line 1 column 0.
- Start-specific fields deserialize immediately. The flattened spec's fields
  buffer until the complete root object has been consumed. A later direct-field
  error or unknown-value syntax error can therefore precede an earlier spec error.
- Duplicate flattened fields are rejected at the final root position. Duplicate
  direct start fields are rejected while reading their second key. Ordinary Spec
  rejects its own duplicates at the second key without parsing the repeated value.
- Errors while reconstructing buffered spec values lose nested paths and use
  the root-end position. Within that buffer, original incoming field order remains.
- Unknown values in an ordinary Spec use IgnoredAny; flatten instead materializes
  Content. A lone surrogate or invalid UTF-8 in an unknown value can therefore
  be accepted by Spec and rejected by Start. Deep unknown arrays also differ.
- Nested Target and Param short sequences are accepted with the actual defaults;
  Serde's externally tagged unit-enum map forms are preserved.

These are parser observations only. MAX_TARGETS, concurrency clamping, write
confirmation, hashes, permissions and service validation are outside this probe.
