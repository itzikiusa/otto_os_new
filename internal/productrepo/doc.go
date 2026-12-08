// Package productrepo owns source Product persistence shared across actual
// feature consumers. Every repository borrows the selected state.Store; this
// package owns no agent, outbound client, filesystem root, or background worker.
// Persistence implementation and source-case mapping do not certify Product's
// service/runtime/HTTP integration (see docs/parity/product-repository-source.json).
package productrepo
