package scripts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
)

type candidateCase struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Code     string          `json:"code"`
	Context  json.RawMessage `json:"ctx"`
	Expected json.RawMessage `json:"-"`
}

func frozenBytes(path, want string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("frozen fixture hash changed: %s", path)
	}
	return raw, nil
}
func loadCandidateCorpus() ([]candidateCase, error) {
	input, err := frozenBytes("../testdata/scripts/corpus.json", "6d88bd18dab65f8922c6e5fb0261e1daa65a91c709618af875a144249b51cd31")
	if err != nil {
		return nil, err
	}
	output, err := frozenBytes("testdata/source-outcomes.json", "7ab8c0c15feaa47e398ca443532651ecaf738e85cf3d2287e370c26130953551")
	if err != nil {
		return nil, err
	}
	var corpus struct {
		Cases []candidateCase `json:"cases"`
	}
	if err = json.Unmarshal(input, &corpus); err != nil {
		return nil, err
	}
	var oracle struct {
		Cases []struct {
			ID      string          `json:"id"`
			Outcome json.RawMessage `json:"outcome"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(output, &oracle); err != nil {
		return nil, err
	}
	if len(corpus.Cases) != 53 || len(oracle.Cases) != 53 {
		return nil, errors.New("frozen source requires all53 inputs/outcomes")
	}
	outcomes := map[string]json.RawMessage{}
	for _, row := range oracle.Cases {
		if row.ID == "" || outcomes[row.ID] != nil {
			return nil, errors.New("duplicate/empty source outcome ID")
		}
		outcomes[row.ID] = row.Outcome
	}
	pre, post := 0, 0
	for i := range corpus.Cases {
		row := &corpus.Cases[i]
		row.Expected = outcomes[row.ID]
		if len(row.Expected) == 0 {
			return nil, fmt.Errorf("missing source outcome: %s", row.ID)
		}
		delete(outcomes, row.ID)
		switch row.Kind {
		case "pre":
			pre++
		case "post":
			post++
		default:
			return nil, errors.New("unknown frozen source job kind")
		}
	}
	if pre != 48 || post != 5 || len(outcomes) != 0 {
		return nil, errors.New("frozen source ID/kind coverage mismatch")
	}
	return corpus.Cases, nil
}
func TestCandidateCorpusIdentityOnly(t *testing.T) {
	rows, err := loadCandidateCorpus()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 53 {
		t.Fatal("not full source corpus")
	}
	for _, row := range rows {
		if !json.Valid(row.Context) || !json.Valid(row.Expected) {
			t.Fatal("invalid frozen JSON")
		}
	}
}
