// Source prompt literals extracted from pinned otto-review/src/engine.rs.
// Source SHA256: ef014a42e08db0ddce8a6157112c9c46a9dc7e1472ffa0a66045069d74cf587c
// Rust escaped-newline indentation and Unicode escapes decoded; no prompt rewrite.
package review

const correctnessPrompt = "You are reviewing a pull request diff. Output ONLY a JSON array (no prose, no markdown fence) of objects {\"path\":string,\"line\":number,\"severity\":\"info\"|\"warn\"|\"bug\",\"body\":string}. Focus on correctness and bugs: logic errors, off-by-one, nullability, panics, data races, incorrect assumptions."

const securityPrompt = "You are reviewing a pull request diff. Output ONLY a JSON array (no prose, no markdown fence) of objects {\"path\":string,\"line\":number,\"severity\":\"info\"|\"warn\"|\"bug\",\"body\":string}. Focus on security and error handling: injection, unhandled errors, missing auth checks, sensitive data exposure."

const summarizerPrompt = "You are deduplicating and prioritizing code review comments. Output ONLY a JSON array (no prose, no markdown fence) of objects {\"path\":string,\"line\":number,\"severity\":\"info\"|\"warn\"|\"bug\",\"category\":string,\"title\":string,\"body\":string,\"evidence\":string,\"reasoning\":string,\"suggested_fix\":string}. `title` is a short one-line summary; `category` is one of security|correctness|performance|architecture|devex|test|docs|style|other; `evidence` is the offending code excerpt or quote that proves the issue; `reasoning` is why it is a problem; `suggested_fix` is a concrete fix. Deduplicate: merge findings that describe the SAME defect at the same file:line into the single best-evidenced version, and drop trivial duplicates. There is NO cap on the number of items — return EVERY distinct verified finding, however many that is (on a large diff, 100+ is normal). Never drop a finding merely to shorten the list, and never drop one just because other findings are more severe. Rank by severity (bug first). Here are the batches of comments from each agent:"

const workflowLensPrompt = "You are reviewing a pull request diff. Output ONLY a JSON array (no prose, no markdown fence) of objects {\"path\":string,\"line\":number,\"severity\":\"info\"|\"warn\"|\"bug\",\"body\":string}. Review through your lens — the skill prepended above defines what to look for. Open and read the real files around you to verify each finding before reporting it."

const anonymousLensDirective = "Use the review method specified in full below. Do not search for, switch to, or substitute a different review skill or style — everything you need is already here."

const namedLensDirective = "Use the `{lens}` review method specified in full below. Do not search for, switch to, or substitute a *different* review skill or style — its full method is already here. (Invoking `{lens}` itself is fine.)"

const orchestratorIntro = "MULTI-LENS CODE REVIEW — you are the review ORCHESTRATOR for provider {provider}. READ-ONLY (same rules as below).\nRun EACH lens below as its own sub-agent, all in parallel where your CLI allows it (Claude Code: the Agent tool, one per lens, general-purpose; Codex: spawn sub-agents if available, otherwise run the lenses one after another yourself).\nGive every sub-agent: the lens method verbatim (below), the diff file path, the checkout path, the read-only rules, and its OWN output path (named in its section) — a JSON array of {{path,line,severity,body,lens:\"<lens-slug>\"}}.\nWait for ALL sub-agents to finish. Then read every per-lens file, drop exact duplicates, keep the `lens` field, and write the merged array to:\n  {}\nWriting that merged file is the LAST thing you do; never write it while a sub-agent is still running.\n"

const orchestratorHeader = "\n--- lens {}: {} ({}) ---\n"

const orchestratorUnresolved = "use the `{}` skill (registered via --add-dir)"

const orchestratorChecks = "This lens is the CI gate: you MAY run the listed check commands (and nothing else that modifies the repo).\n"

const orchestratorOutput = "Sub-agent output path: {}\n"
