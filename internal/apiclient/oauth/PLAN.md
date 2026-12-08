# API Client OAuth closure

Pinned read-only source `1f2ef5417569cd885d4768c34f10deca770c4b6d`: `otto-server/src/routes/api_oauth.rs` (507 lines; five original cases), `routes/api_client.rs:498–723` (direct grants/error/marker resolution), source `otto-apiclient/src/engine/binding.rs:296–341`, core contract and server route/policy tables. This is a real service using the actual existing Repository/SecretStore/guarded transport, not a generic callback provider.

## Exact owned API slice

Four source paths under `/api/v1`:

- POST `/workspaces/{wid}/api-client/oauth2/token`: Editor + API Client Edit; direct client_credentials/password/refresh_token; marker ownership and saved token-host binding before resolving credentials; person-only changed-host confirmation. Dedicated no-redirect client, workspace allow_local retained, 30 seconds, 256 KiB+one prefix, source UTF-8-lossy/small error excerpt and secret scrubbing. Source direct token flow deliberately differs from browser flow (no additional HTTPS-only rule beyond its original guard policy; accepts presence of access_token regardless JSON type, response-read errors are source-partial behavior).
- POST `/workspaces/{wid}/api-client/oauth2/authorize`: Editor + API Client Edit; saved authorization-code request required, checked secret fingerprint/revision snapshot, HTTPS-or-loopback provider endpoints, guarded token host unless real workspace opt-in. Crypto32-byte state/verifier, S256 PKCE, replace reserved authorization query keys, preserve extra pairs, strip fragment; own callback BaseURL. Pending memory flows cap256, expire600 seconds monotonic.
- GET `/workspaces/{wid}/api-client/oauth2/flows/{id}`: initiating user + exact workspace + Editor + API Client View; status/error/request_id only. HEAD inherits original global Edit feature classification. Foreign/expired state404.
- GET `/api-client/oauth2/callback`: source-public one-use state capability, no bearer requirement. Claim pending→exchanging once, owned background exchange continues if browser disconnects; static HTML only. Reload actual user + Editor + API Client Edit before network and before persistence, current allow_local, DNS pin all addresses/no proxy/redirects, 30 seconds and1MiB hard body cap. Recheck same auth/revision/secret fingerprint under shared request lock and SQLite write lock. Update only auth/time; tokens through actual SecretStore marker split, rollback prior secret blob on failed SQL commit. Clear verifier after completion/error. Never expose code, verifier, token or credential map in status/errors/logs.

## Concrete package boundaries

Approved new parent `apiclient/oauth_credentials.go` holds source-specific credential snapshot/read/commit methods using existing private `guardRequest`, `loadBlobChecked`, `SplitAuthSecrets`, actual `state.Store` transaction and exact saved timestamp. No separate credential locks, fake stores or broad existing API edits. Parent types remain neutral so parent never imports the OAuth subpackage.

New `apiclient/oauth.Service` requires actual Store, shared SecretStore, shared netguard.Guard, trusted captured BaseURL and owner context. It uses actual identity/access repositories for browser reload/authorization; direct HTTP request admission uses existing real API-client Policy. Start/status/callback/direct-token methods are concrete; injected process or provider-success callbacks are not used. Close fences admission, cancels and joins accepted callback exchanges, closes its outbound pools; borrowed Store/SecretStore/Guard remain open. Browser-disconnect continuation is separate from daemon shutdown cancellation. Monotonic flow age retains original expiry behavior; no persistent flow rows invented.

New OAuth-specific files in `apiclienthttp` expose separate constructor/handler and matcher; existing generic routes and daemon files remain unchanged. Require actual service +existing real resolver/policy. Callback query extraction uses source lenient form decoding and required/duplicate semantics; static status/error/privacy/extractor/HEAD contracts retained.

## Test sequence and exclusions

First port source five browser cases (RFC7636 vector,32-byte URL-safe entropy, one-use/expiry, auth change, fresh user demotion/disabled). Add real private SQLite/FileStore token transaction/rollback/revision races, actual loopback PKCE/token endpoint, reserved URL keys, owner/role/grant revocation between exchange and save, browser disconnect, no-redirect/body limits/deadline, secret-host confirmation/foreign markers, exact no-secret status/errors and Close join. Private fixture secrets are test-owned. No real profile, provider/browser launch, real Keychain, remote cloud, native/Rust compile or app mount.

Existing readiness/gaps remain separate: real gRPC engine present but three HTTP adapters are newly assigned to inventory_backend; scripts remain explicit unavailable until actual confined helper equivalence. Cookies GET/DELETE, saved request execution, secure-all, automation run/start/cancel and Postman sync adapter gaps are subsequent work, not silently covered by this OAuth slice. No existing source tests are removed/relabelled.

History summaries are already implemented by the generic REST dispatch and are not a missing OAuth dependency. gRPC adapters are owned separately; this plan does not certify their integration.
