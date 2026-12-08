package improve

import "context"

type learningTrail struct{ ID, Kind, Source, Summary string }

func (r repository) learningTrail(ctx context.Context, session string, after *string, since string) ([]learningTrail, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT id,kind,source,summary FROM agent_trail WHERE session_id=? AND id>COALESCE(?,'') AND ts>=? AND (kind='skill' OR (source='user' AND kind IN ('prompt','note'))) ORDER BY id DESC LIMIT 100`, session, after, since)
	if err != nil {
		return nil, dbError("learning trail", err)
	}
	defer rows.Close()
	out := []learningTrail{}
	for rows.Next() {
		var entry learningTrail
		if err := rows.Scan(&entry.ID, &entry.Kind, &entry.Source, &entry.Summary); err != nil {
			return nil, dbError("learning trail", err)
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("learning trail", err)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
