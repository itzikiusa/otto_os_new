# Narrow Otto compatibility changes

Origin: official github.com/twmb/franz-go v1.22.2. The unchanged upstream
BSD-3-Clause LICENSE applies. The coordinator's pristine SHA-256 manifest is
reports/local/franz-go-pristine-source.json. Full compatibility diff and current
changed-file hashes: franz-compatibility.patch and franz-compatibility-patch.json.
The earlier franz-zero-idle-patch.json is a historical checkpoint, before the
additional approved record-count option changed config.go again.

1. ConnIdleTimeout(0) disables idle retirement. Validation/documentation, the
   broker reap ticker and on-demand idle predicate were changed together. All
   nonzero bounds and ordinary Close/cancellation remain upstream.
2. ProducerBatchMaxRecords is opt-in. Omitting it leaves the upstream zero
   sentinel and original byte-only batching. Explicit limits must be positive;
   each topic-partition batch is bounded independently. StreamingCompression is
   rejected with a count limit because merging could undo that bound. Byte
   limits and all other producer behavior remain upstream. OptValues exposes
   the new option according to upstream's introspection contract. Only Otto's
   producer sets 10000, matching source librdkafka batch.num.messages; all other
   roles/library users keep the upstream default.

The extra option is a maintained fork cost. Future upstream updates must replay
both narrow changes, preserve defaults, and pass encoded partition-batch, idle
lifecycle and upstream configuration/introspection checks. No module cache is
modified. No caller Flush approximation implements the production limit;
ManualFlushing appears only in deterministic private boundary tests.
