# Otto Workflows

The UI package contains the current Workflows and Loops pages. Workflows
includes Goals and uses the host Threads runtime for step conversations.
Loops uses the host Agents session view for legacy sessions.

Build `./cmd/otto-plugin-workflows` for the catalog worker. Its version 1
JSONL graph-order request carries node indices and edge pairs. The graph uses
node and edge order to break ties. Install Workflows with Threads to supply
the shared conversation and session controls.

The Go scheduler package also replays decisions to adopt, skip, queue and
start steps, including step numbers across retries. Otto's daemon owns run
admission, persistence, node execution and external actions.

- Run `go test ./...` to replay 11 frozen workflow scenarios through the
  worker envelope and at four slot limits and 25 completion orders per limit.
- From `ui/`, run `npm ci --offline --ignore-scripts --no-audit` followed by
  `npm test` and `npm run build`. Set `OTTO_UI_SOURCE` to the frozen Otto
  `ui/` directory when testing source equivalence.
