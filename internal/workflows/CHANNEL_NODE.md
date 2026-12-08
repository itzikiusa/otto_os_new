# Actual workflow Channel Notify

The node borrows actual channel metadata, credential store and the shared
`channels.Transports` factory. It calls the existing Slack/Telegram adapters;
there is no second sender or successful fallback. Actual enabled push integrations
are scoped to the run workspace and optional exact source channel preference.
Missing credentials are skipped; individual sends warn and continue; zero sends
fails the step. Workflow cancellation joins actual sends before borrowed hosts close.

Substitution merges original persisted run input with current node input, which
wins on duplicate keys, preserving ordered source JSON values and integer widths.
The source uses configured default chats unless a trusted original channel/chat
origin matches that integration. Thread reply stays in that channel only. Although
a source comment mentions a graph chat_id override, executable source does not
read it; this port follows that behavior. Manual HTTP origin spoof stripping stays
in the existing HTTP input boundary.

Private actual Slack/Telegram HTTP adapters and persisted budget_gate→notify runs
passed the focused race gate in3.622s, including plaintext, source headers,
partial failure, missing credentials, unrelated workspace exclusion and blocked
send cancellation/join. Only trusted host transport endpoints target fixture peers;
graph input cannot set an endpoint. The cancellation peer must consume the POST
body before waiting for disconnect; an earlier fixture omitted that and timed out.
No production timeout or assertions were weakened to correct the fixture.

The coordinator ran the mounted application fixture with the actual shared
transport factory in2.868s (combined Channel/Broker/Memory selection), recorded in
`reports/local/workflow-channel-broker-memory-actual-mounted.log`. Root application
wiring supplies that same actual factory to Automation and Workflow hosts.
The two original target/thread helper cases are mapped in the leaf ledger; this
is not full workflow/channel assertion certification.
