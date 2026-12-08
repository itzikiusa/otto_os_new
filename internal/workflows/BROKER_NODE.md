# Actual workflow Broker Peek

`nodes_broker.go` borrows the application's actual `*brokers.Service` and calls
its ordinary `Consume` method. The node accepts only source cluster_id/topic
strings and unsigned limit (default20, capped50, zero retained in the adapter).
Latest start, nil partition/filters/mask, Auto decode and5000ms maximum wait are
fixed source options; graph parameters cannot replace them. The broker service
still applies its own source bounds and owns actual pooled client/tunnel/registry
lifetimes. Workflow shutdown cancels and joins its call before that owner closes.

Output contains only topic/messages/count; messages project partition, offset,
timestamp_ms, decoded key/value text. Missing key/value remains null. No headers,
raw bytes, registry internals or invented successful consumption are substituted.

Missing APIs failed before implementation. Focused race passed in2.838s with the
real service/client over an owned length/correlation/CRC Kafka protocol peer,
actual Auto decoding and persisted workflow output. It also covered blocked Fetch
cancellation/join, the borrowed service's continued operation, and missing/closed/
absent dependencies. No Kafka installation, CLI, SSH or external broker was used.
The peer is narrowly reused test-only from the frozen broker package's fixtures;
there is no transport/consumer reimplementation in production.

Root forwarded the same actual application's broker service. The coordinator ran the mounted HTTP
cluster/workflow/encoded-peer regression successfully in2.357s; report
`reports/local/workflow-broker-actual-mounted-wire.log` retains its evidence.
Exact evidence and remaining scope are in `testdata/broker-node-coverage.json`.
