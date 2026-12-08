# Actual Share/remote management handoff

The implementation uses the actual selected state/auth repository, manager, role/resource checker, shared credentials, audit repository, immutable channels SMTP factory, and per-server transport observer. Constructors do no provider, process, discovery, or socket IO. No source tunnel process API exists in the inventoried family; remote domain setup remains operator-owned.

## Root composition

- Before constructing auth HTTP, create `sharemanagement.NewOTPMailer(ctx, store, secrets, automation.transports)` and supply it as the existing `authhttp.Options.Mailer`. It implements `SendOTP(ctx, ownerID, lockedRecipient, code)` and owns only admission/cancellation/join, borrowing the same Store/Secrets/factory. Its `Close()` must follow auth HTTP request drain and precede borrowed dependency shutdown. It performs no sender lookup until invoked. The sender comes from the share owner's actual verified email-sender row; recipient is supplied by actual auth repository, not the request.
- `ownedCredentialBundle(dir)` returns the stable exposed SecretStore facade and retained actual managed control. Existing `ownedCredentials` delegates. Root should retain that control only when it constructed the bundle; custom injected Secrets without control retain source404. No additional Control, global or credential discovery is needed.
- `composeShareManagement(ctx, store, tokens, policy, manager, bus, automation, options, shareManagementHostOptions{Control,Transport,BaseURL,PrimaryLANIP})` creates the inert actual helper. `dispatchShareManagement(next, helper)` mounts its protected routes. `Close()` cancels/joins HTTP and secret-operation/cancellation callbacks before borrowed manager/credentials/state.
- `Transport` is the actual server's `LivePort() (uint16,bool)` observer. Nil means no live LAN listener. `BaseURL` falls back to captured `options.apiOrigin`. `PrimaryLANIP` is the source no-packet UDP route selection helper; only root may invoke this runtime callback. Workers never execute it. A nil callback performs no LAN inference. The saved network listener setting remains desired state only.

Bindings: POST session share; GET/HEAD session shares; GET/HEAD own auth shares; POST revoke-all; DELETE single share; GET/HEAD security-posture and audit-log; GET/HEAD and PUT email-sender; POST email-sender/verify. Existing three secret-admin routes are composed without recreating their business logic. `HTTPBindings` returns route/method copies. Email-sender DELETE remains405.

Secret/body ordering: actual host class/feature authorization runs before JSON; typed `SecureSecretsReq` extraction runs before local handler root check; semantic `confirm:true` remains after root/human. Admin facade holds admitted secret reads across reset/migration, replaces both cache layers directly over the same retained Control on all outcomes, and preserves legacy read-only fallback/tombstones. A second simultaneous plaintext migration gets the source prompt conflict rather than waiting for a changed mode.

Email-sender set writes the fixed `email-sender-{userID}` secret before upserting/resetting verification, audits SQL NULL detail before actual SMTP verification, then timestamps/audits success. Reverify uses the row's reference, rejects missing/empty password, and records JSON string `"re-verify"`. Source quirk preserved: a failed reverify does not clear an older verified timestamp. Sender/password/address validation is exactly source, with no invented domain/password-length constraints.

## Evidence and limits

Author private gates retain meaningful missingAPI/actual route404, source typed extraction and concurrent migration REDs. Source SMTP invitation/code-only tests exercise STARTTLS/AUTH/DATA, actual AuthRepo verification, SMTP-failure revocation/no successful-mint audit, and owner Close aborting/joining a real blocked SMTP socket. SMTP DATA's mandatory single framing newline is removed by the test decoder before comparing exact source bodies; no arbitrary whitespace trim is used.

The offgraph application test `daemon/share_management_mount_test.go.pending` still deliberately fails four200 expectations with actual404 before root mounting; `/tmp/otto-share-mount-overlay.json` exposes it without breaking the normal graph. No application edits or real profiles/providers/native processes occurred in this feature worker.

The ledger `source-inventory.json` records44 source named cases/135 macro candidates. Thirty-nine original cases have explicit local mappings; five remain pending individual assertion reconciliation. The pending groups are the original central-policy pure test (including an unsupported-method arm), three cross-feature scope/root matrices, and editor input success, which needs root-only actual private PTY execution. Shared auth/authhttp tests are regression consumers, not automatic certification of every source-case assertion. Real daemon/listener/browser/OTP-extend composition is a separate root gate.

The separately approved shared ErrLocked/ErrMissing exact source diagnostics now have actual MasterKeyCell RED→GREEN tests. KeyError::Failed remains a separately reported inherited limitation: source caches Error.to_string and wraps `secret store: {m}`, whereas Go currently retains generic/raw failures and merges malformed hex/wrong-length descriptions. No claim of complete native Keychain error equivalence follows from private FileStore/master-backend tests.


Latest author receipts: full affected packages before source-map additions passed race sharemanagement6.053s/secretshttp1.222s/auth10.416s/authhttp9.104s. After actual source-case additions and the approved two diagnostic literals, full race sharemanagement11.763s/secretshttp1.316s/secrets1.463s passed. Actual offgraph SMTP tests include source14-predicate extension (fresh/old code, pending/verified state, locked recipient, denied open-window extend, ≤12h window), three successful per-share extensions then429, and an unaffected second share. Last coherent daemon helper gate passed3.867s; subsequent daemon compile attempts were separately blocked by active foreign library/context source publication, not a share test failure. Application mount404 remains root-owned RED until root wiring.

## KeyError::Failed primary-source diagnostic review

Read-only comparison; no native Keychain, keyring command, Rust build or installed-profile access was performed. These paths remain a separate discrepancy from the approved Locked/Missing literal correction.

| Boundary | Frozen Rust source | Current Go observation by code inspection |
|---|---|---|
| Native master read/write | `otto-keychain/src/encrypted.rs:111–134` wraps entry/read/write failures as `Error::Internal("keychain master-key entry/read/write: {e}")` | `secrets/key.go` deliberately replaces Backend errors with generic `keychain master-key read failed` / `creation failed`; exact underlying keyring-vs-OSStatus text is not established |
| Malformed encoded key | `encrypted.rs:70–79` distinguishes `secrets: master key item is malformed` from `secrets: master key item has the wrong length` | Both hex decode failure and wrong length become `keychain master-key item malformed` |
| Failed state materialization | `encrypted.rs:262` caches the source `Error.to_string()`, then `:161` converts `KeyError::Failed(m)` into `Error::Internal("secret store: {m}")` | `MasterKeyCell.load` stores the raw Go error and `Fetch` returns it; the extra source `secret store:` layer is absent. Source core `Error::Internal` also contributes its display prefix, so this can preserve a nested `internal:` in the source message |
| Store readback mismatch | `encrypted.rs:290–293`: `keychain master key did not read back after creation` | `key.go`: `master key did not read back after creation` |

The source's native store uses a different backend error vocabulary from Go's Security-framework OSStatus adapter. Merely forwarding arbitrary Backend errors would neither prove exact diagnostics nor establish the source's no-secret-material guarantee. No broad Failed-path change is included in this handoff; native/backend-specific equivalence and synthetic fault-vector normalization need an explicit follow-up decision.


## Mounted source-case follow-up

Root mounted Share/OTP/Control/per-server LivePort and recorded the application recovery/mount race gate5.708s at `reports/local/share-insights-recovery-actual-app-mounted.log`. Author then retained the remaining central policy and cross-feature source matrices. New actual `RoutePolicy` is consumed by Share HTTP (no test-only policy copy); all six original pure decisions pass while unsupported POST `/sessions/{id}/shares` remains router405. Nonroot actual grant controls additionally prove View admits list but denies mint, Edit admits mint, and Agents:None still admits self-owned own-share routes.

All original viewer/editor deny and normal-root predicates now pass against mounted actual services. Source's synthetic global GET `/connections` has no production route in either implementation; its original403 predicate remains in a source-only stub router behind the existing actual generic `mountFeatures.mount` token/scope guard. Separate assertions retain real-app global404 and actual workspace-connections root200/share403. No fake global data route was added. Author gate passed-race2.415s.

The source ledger is now43/44 locally mapped. The final source editor-input case is code-only in `daemon/share_management_pty_interop_test.go`: root-only `OTTO_SHARE_PTY_INTEROP=1`, build tag `otto_share_pty_interop`, test `TestSourceMountedEditorShareCanInputItsSessionActualPTY`. It retains input200 and GET200 and also requires the actual same manager's private `/bin/sh` PTY to echo an independently recognizable executed marker. It kills/joins that owned PTY. Worker has not executed the test or any process/provider; root receipt remains required before marking its mapping executed.
