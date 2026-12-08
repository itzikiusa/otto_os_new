# Bundled skill HTTP

This is the source `otto-skills/src/http.rs` four-route adapter over the actual
shared Library installer. Its contracts, policy order, typed query behavior,
original source assertion ledger and observed private receipts are documented
in [`../bundledskills/PARITY.md`](../bundledskills/PARITY.md).

No duplicate global Library, asset catalog, credentials, simulated install or
placeholder routes are used. `Handler.Handles` limits dispatch to those four
source templates. Source root authority remains required for both POST routes;
Skills Edit alone is insufficient. HEAD uses the source Skills Edit feature rung
while retaining credential read-only classification and full representation
Content-Length with no body. New application mounting is independently owned.
