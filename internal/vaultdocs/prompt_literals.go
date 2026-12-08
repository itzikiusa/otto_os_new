package vaultdocs

// Decoded literal fragments retain the pinned Rust prompt bytes.
const OkfBlock0 = "\nOKF — this vault is OKF-conformant and EVERY note you write MUST comply:\n- YAML frontmatter on every note with at least `type:` (concept/service/endpoint/dataset/decision/runbook/metric/…) and a one-sentence `description:`.\n- Internal references use standard markdown links (relative, `.md`).\n- Keep each folder's `index.md` listing its children up to date.\n"

const OkfBlock1 = "\n--- AUTHORING SKILLS (follow these methods exactly) ---\n"

const OkfBlock2 = "\n--- END AUTHORING SKILLS ---\n"

const OkfBlock3 = "You have the `okf-authoring` skill available — invoke it before writing.\n"

const BuildWriterPrompt0 = "OTTO_TASK: vault_docs_write\n"

const BuildWriterPrompt1 = "You are WRITER AGENT {n} of {m} documenting the request below into Otto vault {vault_id}. Peers cover the same request independently; a summarizer consolidates all drafts afterwards.\n\nRULES — follow exactly:\n- Write DRAFT notes ONLY under `{dir}/` (vault-relative). NO edits anywhere else in the vault.\n- Write every note via the otto MCP tool `otto_vault_write` with vault_id {vault_id} and a path like `{dir}/<topic>.md` (parent folders are auto-created).\n- Cover the request thoroughly; split into multiple focused notes where that helps, cross-linked with standard markdown links.\n- Read existing notes first (`otto_vault_list` / `otto_vault_read`) when the request builds on them.\n"

const BuildWriterPrompt2 = "You are the WRITER AGENT producing FINAL documentation for the request below into Otto vault {vault_id}.\n\nRULES — follow exactly:\n- Write the final notes directly under {dd} via the otto MCP tool `otto_vault_write` with vault_id {vault_id} (parent folders are auto-created).\n- Cover the request thoroughly; split into multiple focused notes where that helps, cross-linked with standard markdown links.\n- Read existing notes first (`otto_vault_list` / `otto_vault_read`) when the request builds on them.\n"

const BuildWriterPrompt3 = "- Update (or create) {dd}'s `index.md` to reference the notes you wrote.\n"

const BuildWriterPrompt4 = "- EXAMPLES ARE REAL: every request/response/payload example must be a concrete body with the actual field names from the code (DTOs, handlers, tests, fixtures) and plausible values. NEVER a meta-description in example position — `{\"note\": \"DTO fields per handler\"}` is a FAILED example.\n- COMPLETENESS: when the request demands an inventory (flows, routes, tables, topics), enumerate the FULL inventory from the code FIRST, then cover EVERY item — no sampling, no representative subset. Before finishing, re-count: items documented must equal items enumerated; if they differ, keep writing.\n"

const BuildWriterPrompt5 = "\nFINALLY, write a results file to this exact filesystem path: `{rp}` containing ONLY this JSON (every vault-relative note path you wrote): {{\"written\": [\"path/to/note.md\", ...]}}\n"

const BuildWriterPrompt6 = "\nWhen done, reply with a ONE-LINE summary of what you wrote.\n"

const BuildWriterPrompt7 = "\nRequest:\n{user_prompt}\n"

const BuildSummarizerPrompt0 = "OTTO_TASK: vault_docs_summarize\nYou are the SUMMARIZER. {m} writer agents drafted documentation for the SAME request in Otto vault {vault_id}; their drafts are inlined below (total inlined content is capped at {DRAFT_INLINE_CAP} chars — a draft marked [truncated] or [not inlined] has its full content on disk, read it with `otto_vault_read`).\n\nCONSOLIDATE — follow exactly:\n- Produce ONE coherent, deduplicated set of FINAL notes under {dd} via `otto_vault_write` (vault_id {vault_id}).\n- Prefer the best content per topic; merge overlaps; fix contradictions. Do NOT copy drafts in verbatim as duplicates.\n- Do NOT write anything under `_drafts/` — finals only.\n- A draft marked [truncated] or [not inlined] MUST be read in full via `otto_vault_read` before you write the final note it feeds — never consolidate from the truncation.\n- COVERAGE IS THE UNION: every distinct flow/route/table/topic ANY writer documented must survive into the finals as its own note/section. Do NOT collapse distinct flows into one generic \"route family\" note.\n- EXAMPLES ARE REAL: keep the most concrete request/response/payload examples from the drafts in every final note. NEVER replace them with meta-placeholders — `{{\"note\": \"DTO fields per handler\"}}` is a FAILED example. If no draft has a real example, lift one from the repository code; omit the example section entirely rather than writing a stub.\n"

const BuildSummarizerPrompt1 = "- OKF vault: give every final note conformant frontmatter, refresh {dd}'s `index.md`, then run `otto_vault_okf_validate` (vault_id {vault_id}) and fix EVERY error it reports.\n"

const BuildSummarizerPrompt2 = "\nFINALLY, write a results file to this exact filesystem path: `{results_path}` containing ONLY this JSON (every vault-relative note path you wrote): {{\"written\": [\"path/to/note.md\", ...]}}\nThen reply with a ONE-LINE summary.\n"

const BuildSummarizerPrompt3 = "\nRequest the writers documented:\n{user_prompt}\n"

const BuildSummarizerPrompt4 = "\nDRAFTS:\n"

const BuildSummarizerPrompt5 = "\n### {path}\n"

const BuildSummarizerPrompt6 = "[not inlined — read via otto_vault_read]\n"

const BuildSummarizerPrompt7 = "\n[truncated]\n"

const BuildRefinePrompt0 = "OTTO_TASK: vault_docs_refine\nApply this instruction to the SAME note `{path}` in Otto vault {vault_id}. Its current content hash is now `{hash}` — pass it as if_hash when you write (re-read + re-apply on a conflict).\n\nInstruction:\n{user_prompt}\n\nReply with ONE line describing the change.\n"

const BuildRefinePrompt1 = "OTTO_TASK: vault_docs_refine\nYou are refining the note `{path}` in Otto vault {vault_id}. Its current content hash is `{hash}`; the current content is inlined below (capped at {REFINE_INLINE_CAP} chars{trunc} — the full note is on disk via `otto_vault_read`).\n\nRULES — follow exactly:\n- Apply the instruction by writing the FULL revised note via `otto_vault_write` (vault_id {vault_id}, path `{path}`, if_hash `{hash}`).\n- On a hash conflict, re-read with `otto_vault_read` and re-apply.\n"

const BuildRefinePrompt2 = "- OKF vault: keep the note conformant. AUGMENT, don't rewrite — existing headings survive unless the instruction says otherwise.\n"

const BuildRefinePrompt3 = "\nCURRENT CONTENT:\n{inlined}\n\nInstruction:\n{user_prompt}\n\nReply with ONE line describing the change.\n"

const BuildReviewerPrompt0 = "\nADDITIONAL FOCUS (narrows, never waives the method):\n{value}\n"

const BuildReviewerPrompt1 = "OTTO_TASK: vault_docs_review\nYou are an INDEPENDENT REVIEWER in review round {iteration}. Review the current FINAL documentation under {target} in Otto vault {vault_id} against the original request and the real repository in your working directory.\n\nMETHOD — open and follow the complete `{skill}` package starting at:\n`{package_path}`\nRead its referenced checklists and examples before judging the bundle.{focus}\nREVIEW RULES — follow exactly:\n- This is read-only with respect to the vault: never call a vault write, rename, or delete tool and never repair findings yourself.\n- Reconcile the current `coverage.md`, final notes, indexes, and deterministic audit output against real code. Do not blindly repeat audit candidates.\n- Every finding must be proven by a real repository path and line and/or an exact documentation path and section. Reject speculative findings and stylistic preferences.\n- Re-read the current bundle in this round; do not repeat a finding already repaired.\n- `[]` is clean only after completing every mandatory check in the method.\n\nOUTPUT — write ONLY one JSON array to `{results_path}`. Each item must have exactly:\n{{\"severity\":\"blocking|major|minor\",\"category\":\"coverage|api|data|runtime|evidence|quality\",\"summary\":\"...\",\"evidence\":[{{\"repo_path\":\"path\",\"line\":1}},{{\"doc_path\":\"path.md\",\"section\":\"Heading\"}}],\"missed_item\":\"...\",\"required_fix\":\"...\"}}\nMissing, malformed, wrapped, or prose-contaminated output is an error.\n{rules}\nORIGINAL REQUEST:\n{original_request}\n"

const BuildRevisionPrompt0 = "OTTO_TASK: vault_docs_revise\nResume as the FINAL AUTHOR for review round {iteration}. Repair the current final documentation under {target} in Otto vault {vault_id}.\n\nREVISION RULES — follow exactly:\n- Re-read the affected source and current notes; apply every valid required_fix below.\n- Preserve correct existing material. Resolve the underlying omission, not only its wording.\n- Refresh `coverage.md`, neighboring `index.md` files, links, examples, diagrams, and text artifacts affected by a repair.\n- Run `otto_vault_okf_validate` and the bundle audit; fix every introduced error.\n- Write through the guarded Otto vault tools only.\n{rules}\nFINALLY, write ONLY this JSON shape to `{results_path}` with every vault-relative path changed in this revision: {{\"written\": [\"path/to/changed.md\", ...]}}\n\nORIGINAL REQUEST:\n{original_request}\n\nCOMBINED SOURCE-BACKED FINDINGS:\n{findings_json}\n"

const DoneMarker0 = "otto-vaultdocs-done-{}.json"

const DoneMarker1 = "\nLAST OF ALL — strictly after every other step above is complete — write exactly one JSON object {{\"status\":\"done\",\"summary\":\"one-line summary\"}} to `{}`. Writing this file ends your turn; never write it early.\n"

const DocsStepRules = "\nEXECUTION RULES:\n- Do ALL of the work yourself in THIS turn. Do NOT spawn, launch, or delegate to sub-agents, background agents, parallel workers, or the Task tool. No run_in_background, no fan-out — you are the only agent.\n- Do NOT end your turn until the work is fully complete. Never stop early to \"wait for\" something you started.\n"
