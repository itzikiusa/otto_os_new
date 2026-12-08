package proof

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

func (r *Repository) SetRepoProofConfig(ctx context.Context, id string, config RepoProofConfig) error {
	raw, err := orderedjson.Marshal(config)
	if err != nil {
		return storageError("serialize proof_config", err)
	}
	result, err := r.store.Writer.ExecContext(ctx, `UPDATE repos SET proof_config_json=? WHERE id=?`, string(raw), id)
	if err != nil {
		return storageError("set repo proof config", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return core.Error{Kind: core.NotFound, Detail: "repo " + id}
	}
	return nil
}

func RepoConfigSchema() serdejson.Schema {
	return serdejson.Schema{Name: "RepoProofConfig", Fields: []serdejson.Field{{Name: "require_test", Kind: serdejson.Bool, Default: true}, {Name: "test_cmd", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "require_ci", Kind: serdejson.Bool, Default: true}, {Name: "require_pr_consistency", Kind: serdejson.Bool, Default: true}, {Name: "require_review", Kind: serdejson.Bool, Default: true}}}
}
func decodeRepoConfig(raw []byte) (RepoProofConfig, error) {
	var config RepoProofConfig
	fields, err := serdejson.Parse(raw, RepoConfigSchema())
	if err != nil {
		return config, errors.New(err.Plain())
	}
	filtered, marshalErr := json.Marshal(fields)
	if marshalErr != nil {
		return config, marshalErr
	}
	decodeErr := json.Unmarshal(filtered, &config)
	return config, decodeErr
}
