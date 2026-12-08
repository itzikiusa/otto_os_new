# Concrete shared report delivery

`New(ctx, Options{Store, Secrets, Transports})` borrows the actual selected `*state.Store`, existing `secrets.SecretStore` (including root's current Cache) and immutable `channels.Transports`. It starts no scheduler, polling, secret discovery or network request. Missing/typed-nil dependencies and canceled lifetime are rejected. `UsesStore` lets the host refuse mixed-profile composition.

`Deliver(ctx, workspaceID, owner, name, destination, summary, report) Result` implements source `report_delivery::deliver_destination`: none is quiet; channel lookup uses real integration rows and the source fixed bot secret names; channel integration `enabled` is intentionally not a report delivery gate. Destination chat overrides configured chat, then the actual formatted send precedes `report.md` attachment. Both body and attachment use the shared source redactor. Verified sender metadata and its opaque secret reference are required for email. Webhook sends two actual guarded requests. `Result{Delivered:true,Error:...}` preserves the source body-delivered/attachment-failed outcome. No external account was used in tests.

`DeliverWebhook` is the concrete attachment delivery primitive for other source consumers; it preserves its source caller-owned redaction boundary. `WriteReport` uses ordinary parent creation/write, preserving symlink/`..` OS resolution and the caller's umask. It is not the Vault durability/confinement protocol. Root's isolated umask fixture observed RED0644 versus0664, then production was corrected to source0666 creation; root isolated rerun passed1.556s (`reports/local/reportdelivery-actual-umask-green.log`), with its original assertion unchanged.

`Close` fences admissions, cancels and joins accepted calls, then returns without closing borrowed dependencies. The host must close Automation/Assistant producers before this service, then channel transports/secret authority/store. Source completion delivery cannot be canceled by a later user Stop after execution ownership is released; service shutdown can cancel network delivery. There is no untracked producer goroutine in this leaf.

Physical host composition:

```go
transports := channels.NewTransports(channels.TransportOptions{})
delivery, err := reportdelivery.New(lifetime, reportdelivery.Options{
    Store: selectedStore, Secrets: existingSecrets, Transports: transports,
})
// Borrow delivery in Automation ScheduledOptions and Assistant host.
// Close producer admission/work before delivery.Close, then shared dependencies.
```

`TransportOptions` overrides are trusted host wiring for actual private protocol fixtures, never HTTP request fields. Zero options select source public endpoints, verified Gmail STARTTLS and outbound webhook netguard. No second cache or credentials authority is constructed.

Evidence: missing API RED preceded implementation; six actual private SQLite/HTTP/admission tests passed2.482s. Combined bounded race gate passed reportdelivery3.016s, channels1.341s, channelsrepo1.895s, channelmodel cached, automation19.894s. These are selected tests, not external-provider or whole Channels certification. Gmail's STARTTLS/AUTH/multipart/Verify is separately exercised by real owned SMTP fixtures in `channels/email_test.go`; an end-to-end positive delivery-to-Gmail integration and exact third-party header/mailbox exhaustive equivalence remain additional review obligations.
