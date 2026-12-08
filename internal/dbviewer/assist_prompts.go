package dbviewer

import (
	"otto/internal/dbdrivers/model"
	"strconv"
	"strings"
)

// Seed text is copied from the frozen source db_assist.rs builders.
const (
	assistPromptTemplate = "OTTO_TASK: db_assist\n" +
		"You are a database expert helping a user explore the `{conn_name}` ({engine}) connection in Otto. Active database: {active_db}.\n" +
		"\n" +
		"Your working directory contains:\n" +
		"- SCHEMA.md — the COMPLETE schema (tables, columns, primary keys, foreign keys). READ IT FIRST.\n" +
		"- CONTEXT.md — the connection details and the user's question.\n" +
		"{result_line}- q — an executable tool that runs READ-ONLY SQL against the LIVE database and prints the rows.\n" +
		"\n" +
		"You CANNOT connect to any database yourself. To inspect real data, run:\n" +
		"  ./q '<read-only SQL>'\n" +
		"It executes the SQL read-only (writes/DDL are rejected) and prints the resulting rows. Use it to check real values, counts, and distributions, and to VALIDATE your query before you finalize it.\n" +
		"\n" +
		"TASK: {task}\n" +
		"\n" +
		"When you have the answer:\n" +
		"1. Write your FINAL SQL query to a file named `ANSWER.sql` (the raw query only — no ``` fences, no prose).\n" +
		"2. Write a single-line plain-English explanation to a file named `NOTE.txt`.\n" +
		"Never run, write, or suggest INSERT/UPDATE/DELETE/DDL — this is strictly read-only.\n" +
		"\n" +
		"Question: {question}\n"
	assistContextTemplate = "# DB Assistant context\n" +
		"\n" +
		"- Connection: {conn_name}\n" +
		"- Engine: {engine}\n" +
		"- Active database: {active_db}\n" +
		"- Mode: {mode}\n" +
		"\n" +
		"## Question\n" +
		"{question}\n" +
		"\n" +
		"## How to work\n" +
		"1. Read `SCHEMA.md` for the full schema.\n" +
		"2. Inspect real data with `./q '<read-only SQL>'` (read-only; it prints rows).\n" +
		"3. {task}\n" +
		"4. Write the final query to `ANSWER.sql` and a one-line explanation to `NOTE.txt`.\n" +
		"\n" +
		"You cannot connect to any database directly — only the `./q` tool reaches it, read-only.\n"
	assistResultTemplate = "# Statement + result under examination\n" +
		"\n" +
		"{result_context}\n" +
		"\n" +
		"Examine this and write a refined/follow-up query to `ANSWER.sql`.\n"
	assistSummaryTemplate = "OTTO_TASK: db_assist\n" +
		"Write a concise SUMMARY.md of this investigation to a file named `SUMMARY.md`. Cover: what was asked, the final query (from ANSWER.sql), and the key findings — in clean Markdown. Reply with one short sentence confirming you wrote it."
	assistQTemplate = "#!/usr/bin/env bash\n" +
		"# Otto DB Assistant — READ-ONLY query tool. Usage: ./q 'SELECT ...'\n" +
		"set -euo pipefail\n" +
		"SQL=\"$*\"\n" +
		"if [ -z \"$SQL\" ]; then echo 'usage: ./q \"<read-only SQL>\"' >&2; exit 2; fi\n" +
		"BASE=\"http://127.0.0.1:{port}\"\n" +
		"AID=\"{aid}\"\n" +
		"KEY=\"{key}\"\n" +
		"if command -v jq >/dev/null 2>&1; then\n" +
		"  BODY=$(printf '%s' \"$SQL\" | jq -Rs '{sql: .}')\n" +
		"elif command -v python3 >/dev/null 2>&1; then\n" +
		"  BODY=$(SQL=\"$SQL\" python3 -c 'import json,os;print(json.dumps({\"sql\":os.environ[\"SQL\"]}))')\n" +
		"else\n" +
		"  ESC=$(printf '%s' \"$SQL\" | sed 's/\\\\/\\\\\\\\/g; s/\"/\\\\\"/g' | tr '\\n' ' ')\n" +
		"  BODY=\"{\\\"sql\\\":\\\"$ESC\\\"}\"\n" +
		"fi\n" +
		"RESP=$(curl -s -X POST \"$BASE/api/v1/db-assist/$AID/query\" -H \"x-assist-key: $KEY\" -H 'content-type: application/json' -d \"$BODY\")\n" +
		"if command -v jq >/dev/null 2>&1; then\n" +
		"  echo \"$RESP\" | jq -r 'if .error then \"ERROR: \" + .error else ((([.columns | join(\"\\t\")]) + ([.rows[]? | map(tostring) | join(\"\\t\")])) | join(\"\\n\")) end'\n" +
		"else\n" +
		"  echo \"$RESP\"\n" +
		"fi\n"
)

func NormalizeAssistMode(mode string) string {
	switch mode {
	case "ask", "investigate":
		return mode
	default:
		return "nl"
	}
}
func assistModeTask(mode string) string {
	switch mode {
	case "ask":
		return "Answer the user's free-form question about the data or schema. If a SQL query best answers it, also write that query to ANSWER.sql."
	case "investigate":
		return "Examine the statement and result described in RESULT.md. Explain what it shows, spot anything notable, and write a refined or follow-up query to ANSWER.sql."
	default:
		return "Produce ONE runnable SQL query that answers the question. Validate it with ./q before finalizing, then write it to ANSWER.sql."
	}
}
func BuildAssistPrompt(connection, engine, database, question, mode string) string {
	result := ""
	if mode == "investigate" {
		result = "- RESULT.md — the statement + result sample you are asked to examine.\n"
	}
	return strings.NewReplacer("{conn_name}", connection, "{engine}", engine, "{active_db}", database, "{question}", question, "{result_line}", result, "{task}", assistModeTask(mode)).Replace(assistPromptTemplate)
}
func BuildAssistContext(connection, engine, database, question, mode string) string {
	return strings.NewReplacer("{conn_name}", connection, "{engine}", engine, "{active_db}", database, "{question}", question, "{mode}", mode, "{task}", assistModeTask(mode)).Replace(assistContextTemplate)
}
func BuildAssistResult(context string) string {
	return strings.ReplaceAll(assistResultTemplate, "{result_context}", context)
}
func AssistSummaryPrompt() string { return assistSummaryTemplate }
func BuildAssistQScript(port uint16, id, key string) string {
	return strings.NewReplacer("{port}", strconv.FormatUint(uint64(port), 10), "{aid}", id, "{key}", key).Replace(assistQTemplate)
}
func AssistNodeLabel(node *string) string {
	raw := ""
	if node != nil {
		raw = *node
	}
	if value := model.ParseNodePath(raw).Get("db"); value != nil {
		raw = *value
	}
	if raw == "" {
		return "(default)"
	}
	return raw
}
func AssistFirstLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if text := strings.TrimSpace(line); text != "" {
			return text
		}
	}
	return "Done."
}
