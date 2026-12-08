package dbviewer

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
	"strings"
)

type FailedAttempt struct{ SQL, Error string }
type DraftContext struct {
	Engine                  model.Engine
	SchemaSummary, Question string
	Prior                   *FailedAttempt
}
type SQLDrafter interface {
	Draft(context.Context, DraftContext) (string, error)
}
type SQLValidator interface {
	Validate(context.Context, string) (string, error)
}
type NLToSQLOutcome struct {
	SQL      string   `json:"sql"`
	Plan     string   `json:"plan"`
	Attempts uint32   `json:"attempts"`
	Warnings []string `json:"warnings"`
}

func ExtractSQL(raw string) string {
	text := strings.TrimSpace(raw)
	if start := strings.Index(text, "```"); start >= 0 {
		body := text[start+3:]
		if _, after, ok := strings.Cut(body, "\n"); ok {
			body = after
		}
		if end := strings.Index(body, "```"); end >= 0 {
			body = body[:end]
		}
		return strings.TrimSpace(body)
	}
	return text
}
func DriveNLToSQL(ctx context.Context, parser sqlast.Parser, engine model.Engine, question, summary string, drafter SQLDrafter, validator SQLValidator, maxAttempts uint32) (NLToSQLOutcome, error) {
	maxAttempts = max(1, min(4, maxAttempts))
	var prior *FailedAttempt
	warnings := []string{}
	lastError := "the model did not produce a runnable read query"
	for attempt := uint32(1); attempt <= maxAttempts; attempt++ {
		request := DraftContext{Engine: engine, SchemaSummary: summary, Question: question}
		if prior != nil {
			copy := *prior
			request.Prior = &copy
		}
		raw, e := drafter.Draft(ctx, request)
		if e != nil {
			return NLToSQLOutcome{}, e
		}
		sql := ExtractSQL(raw)
		if sql == "" {
			lastError = "the model returned an empty query"
			prior = &FailedAttempt{SQL: sql, Error: lastError}
			continue
		}
		if StatementIsWrite(ctx, parser, engine, sql) {
			lastError = "NL→SQL only produces read queries, but the draft was a write/DDL"
			warnings = append(warnings, fmt.Sprintf("attempt %d: discarded a non-read draft", attempt))
			prior = &FailedAttempt{SQL: sql, Error: lastError}
			continue
		}
		plan, e := validator.Validate(ctx, sql)
		if e == nil {
			return NLToSQLOutcome{SQL: sql, Plan: plan, Attempts: attempt, Warnings: warnings}, nil
		}
		lastError = e.Error()
		prior = &FailedAttempt{SQL: sql, Error: lastError}
	}
	return NLToSQLOutcome{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("could not produce a valid read query after %d attempts; last error: %s", maxAttempts, lastError)}
}

type ServiceValidator struct {
	DB                   *Service
	ConnectionID, UserID string
	Node                 *string
}

func (v ServiceValidator) Validate(ctx context.Context, sql string) (string, error) {
	return v.DB.ExplainValidate(ctx, v.ConnectionID, v.UserID, v.Node, sql)
}

func (s *Service) DriveNL(ctx context.Context, engine model.Engine, question, summary string, drafter SQLDrafter, validator SQLValidator, attempts uint32) (NLToSQLOutcome, error) {
	return DriveNLToSQL(ctx, s.parser, engine, question, summary, drafter, validator, attempts)
}
