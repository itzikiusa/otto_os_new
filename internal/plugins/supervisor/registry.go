package supervisor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"otto/internal/plugins/protocol"
	"otto/internal/serdejson"
)

// SQLiteRegistry uses existing migration-0062 tables on explicit caller-owned
// handles. It neither opens a profile nor creates or mutates migration history.
type SQLiteRegistry struct{ reader, writer *sql.DB }

func NewSQLiteRegistry(reader, writer *sql.DB) *SQLiteRegistry {
	return &SQLiteRegistry{reader: reader, writer: writer}
}

const columns = "slug,name,icon,version,description,source,exec_json,ui_dir,health,enabled,token,installed_at"

type scanner interface{ Scan(...any) error }

func scanRecord(row scanner) (*protocol.Record, error) {
	var p protocol.Record
	var execJSON string
	var ui sql.NullString
	var enabled int
	err := row.Scan(&p.Slug, &p.Name, &p.Icon, &p.Version, &p.Description, &p.Source, &execJSON, &ui, &p.Health, &enabled, &p.Token, &p.InstalledAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, invalid := serdejson.ParseField([]byte(execJSON), serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}})
	if invalid != nil {
		return nil, fmt.Errorf("plugin exec_json parse: %s", invalid.Plain())
	}
	if e := json.Unmarshal(raw, &p.Exec); e != nil {
		return nil, fmt.Errorf("plugin exec_json parse: %w", e)
	}
	if ui.Valid {
		p.UIDir = &ui.String
	}
	p.Enabled = enabled != 0
	return &p, nil
}
func (r *SQLiteRegistry) Get(ctx context.Context, slug string) (*protocol.Record, error) {
	return scanRecord(r.reader.QueryRowContext(ctx, "SELECT "+columns+" FROM plugins WHERE slug = ?", slug))
}
func (r *SQLiteRegistry) List(ctx context.Context) ([]protocol.Record, error) {
	rows, err := r.reader.QueryContext(ctx, "SELECT "+columns+" FROM plugins ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.Record{}
	for rows.Next() {
		p, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}
func (r *SQLiteRegistry) Upsert(ctx context.Context, p protocol.Record) (protocol.Record, error) {
	argv := p.Exec
	if argv == nil {
		argv = []string{}
	}
	args, err := json.Marshal(argv)
	if err != nil {
		return protocol.Record{}, err
	}
	if p.InstalledAt == "" {
		p.InstalledAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err = r.writer.ExecContext(ctx, `INSERT INTO plugins (slug,name,icon,version,description,source,exec_json,ui_dir,health,enabled,token,installed_at) VALUES (?,?,?,?,?,?,?,?,?,0,?,?) ON CONFLICT(slug) DO UPDATE SET name=excluded.name,icon=excluded.icon,version=excluded.version,description=excluded.description,source=excluded.source,exec_json=excluded.exec_json,ui_dir=excluded.ui_dir,health=excluded.health,token=excluded.token,enabled=0`, p.Slug, p.Name, p.Icon, p.Version, p.Description, p.Source, string(args), p.UIDir, p.Health, p.Token, p.InstalledAt)
	if err != nil {
		return protocol.Record{}, err
	}
	stored, err := r.Get(ctx, p.Slug)
	if err != nil {
		return protocol.Record{}, err
	}
	if stored == nil {
		return protocol.Record{}, errors.New("plugin vanished after upsert")
	}
	return *stored, nil
}
func (r *SQLiteRegistry) SetEnabled(ctx context.Context, slug string, enabled bool) error {
	_, err := r.writer.ExecContext(ctx, "UPDATE plugins SET enabled = ? WHERE slug = ?", enabled, slug)
	return err
}
func (r *SQLiteRegistry) Delete(ctx context.Context, slug string) error {
	_, err := r.writer.ExecContext(ctx, "DELETE FROM plugins WHERE slug = ?", slug)
	return err
}
func (r *SQLiteRegistry) FindEnabledByToken(ctx context.Context, token string) (*protocol.Record, error) {
	return scanRecord(r.reader.QueryRowContext(ctx, "SELECT "+columns+" FROM plugins WHERE token = ? AND enabled = 1", token))
}
