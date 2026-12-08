package mongodb

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"otto/internal/dbdrivers/model"
	"otto/internal/orderedjson"
	"otto/internal/redact"
)

func TestBSONSubdocumentsRedactThroughRedactJSONPreservingOrder(t *testing.T) {
	doc := bson.D{
		{Key: "_id", Value: int64(1)},
		{Key: "user", Value: "alice_public_332"},
		{Key: "auth", Value: bson.D{
			{Key: "password", Value: "$2a$10$nestedObjPassword332"},
			{Key: "api_key", Value: "sk_live_nestedObjApiKey332"},
			{Key: "token", Value: "tok_nested_secret_332"},
			{Key: "email", Value: "nested_pii@example.com"},
			{Key: "jwt", Value: "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJuZXN0ZWQifQ.nestedSig12345"},
			{Key: "role", Value: "viewer"},
		}},
		{Key: "items", Value: bson.A{
			bson.D{
				{Key: "label", Value: "keep_label"},
				{Key: "secret", Value: "arr_secret_332"},
				{Key: "contact", Value: "reach arr@example.com now"},
			},
		}},
		{Key: "deep", Value: bson.D{
			{Key: "z_note", Value: "ok_note"},
			{Key: "a_nested", Value: bson.D{
				{Key: "password", Value: "deep_pwd_332"},
				{Key: "ok", Value: true},
			}},
		}},
	}

	result := docsToResult([]bson.D{doc}, false, time.Now())
	if len(result.Rows) != 1 || len(result.Rows[0]) != 5 {
		t.Fatalf("unexpected shape: cols=%d rows=%d", len(result.Columns), len(result.Rows))
	}
	if _, ok := result.Rows[0][2].(*orderedjson.Object); !ok {
		t.Fatalf("auth cell type = %T, want *orderedjson.Object", result.Rows[0][2])
	}

	for i, cell := range result.Rows[0] {
		result.Rows[0][i] = redact.RedactJSON(cell).Value
	}

	authRaw, err := json.Marshal(result.Rows[0][2])
	if err != nil {
		t.Fatalf("marshal redacted auth: %v", err)
	}
	wantAuth := `{"password":"[redacted]","api_key":"[redacted]","token":"[redacted]","email":"[redacted]","jwt":"[redacted]","role":"viewer"}`
	if string(authRaw) != wantAuth {
		t.Fatalf("auth redacted JSON = %s, want %s", authRaw, wantAuth)
	}

	itemsRaw, err := json.Marshal(result.Rows[0][3])
	if err != nil {
		t.Fatalf("marshal redacted items: %v", err)
	}
	wantItems := `[{"label":"keep_label","secret":"[redacted]","contact":"reach [redacted] now"}]`
	if string(itemsRaw) != wantItems {
		t.Fatalf("items redacted JSON = %s, want %s", itemsRaw, wantItems)
	}

	deepRaw, err := json.Marshal(result.Rows[0][4])
	if err != nil {
		t.Fatalf("marshal redacted deep: %v", err)
	}
	wantDeep := `{"z_note":"ok_note","a_nested":{"password":"[redacted]","ok":true}}`
	if string(deepRaw) != wantDeep {
		t.Fatalf("deep redacted JSON = %s, want %s", deepRaw, wantDeep)
	}

	fullRaw, err := json.Marshal(result.Rows[0])
	if err != nil {
		t.Fatalf("marshal row: %v", err)
	}
	for _, secret := range []string{
		"$2a$10$nestedObjPassword332",
		"sk_live_nestedObjApiKey332",
		"tok_nested_secret_332",
		"nested_pii@example.com",
		"eyJhbGciOiJIUzI1NiJ9",
		"nestedSig12345",
		"arr_secret_332",
		"arr@example.com",
		"deep_pwd_332",
	} {
		if strings.Contains(string(fullRaw), secret) {
			t.Fatalf("secret %q leaked in %s", secret, fullRaw)
		}
	}
	if !strings.Contains(string(fullRaw), `"alice_public_332"`) {
		t.Fatalf("non-sensitive field lost in %s", fullRaw)
	}

	// Plain BSON conversion (used by explain / command replies) also emits *orderedjson.Object.
	plain := bsonToJSONPlain(bson.D{
		{Key: "z_keep", Value: "plain_ok"},
		{Key: "auth", Value: bson.D{
			{Key: "token", Value: "plain_tok_332"},
			{Key: "note", Value: "mail plain@example.com"},
		}},
	})
	plainRedacted := redact.RedactJSON(plain).Value
	plainRaw, err := json.Marshal(plainRedacted)
	if err != nil {
		t.Fatalf("marshal plain redacted: %v", err)
	}
	wantPlain := `{"z_keep":"plain_ok","auth":{"token":"[redacted]","note":"mail [redacted]"}}`
	if string(plainRaw) != wantPlain {
		t.Fatalf("plain redacted JSON = %s, want %s", plainRaw, wantPlain)
	}

	// Spilled $other column (>maxDocColumns) also redacts nested sensitive fields.
	wideDoc := bson.D{{Key: "_id", Value: int64(1)}}
	for i := 0; i < maxDocColumns; i++ {
		wideDoc = append(wideDoc, bson.E{Key: fmt.Sprintf("col_%d", i), Value: int64(i)})
	}
	spilledDoc := bson.D{
		{Key: "_id", Value: int64(2)},
		{Key: "spilled_auth", Value: bson.D{
			{Key: "password", Value: "spilled_pwd_332"},
			{Key: "label", Value: "spilled_ok"},
		}},
	}
	spilledResult := docsToResult([]bson.D{wideDoc, spilledDoc}, false, time.Now())
	if len(spilledResult.Columns) != maxDocColumns+1 || spilledResult.Columns[maxDocColumns].Name != "$other" || len(spilledResult.Rows) != 2 {
		t.Fatalf("unexpected spilled shape: cols=%d rows=%d", len(spilledResult.Columns), len(spilledResult.Rows))
	}
	otherCell := spilledResult.Rows[1][maxDocColumns]
	if _, ok := otherCell.(*orderedjson.Object); !ok {
		t.Fatalf("$other cell type = %T, want *orderedjson.Object", otherCell)
	}
	otherRaw, err := json.Marshal(redact.RedactJSON(otherCell).Value)
	if err != nil {
		t.Fatalf("marshal redacted $other: %v", err)
	}
	wantOther := `{"spilled_auth":{"password":"[redacted]","label":"spilled_ok"}}`
	if string(otherRaw) != wantOther {
		t.Fatalf("$other redacted JSON = %s, want %s", otherRaw, wantOther)
	}

	// Nested clipping still tracks truncation on *orderedjson.Object.
	longDoc := bson.D{{Key: "nested", Value: bson.D{{Key: "text", Value: strings.Repeat("x", model.MaxCellChars+5)}}}}
	clippedResult := docsToResult([]bson.D{longDoc}, false, time.Now())
	if !clippedResult.CellsTruncated {
		t.Fatal("expected CellsTruncated=true for nested *orderedjson.Object")
	}

	// Typed conversion still round-trips through jsonToBSON preserving field order.
	orderedDoc := bson.D{{Key: "z", Value: int64(2)}, {Key: "a", Value: int64(1)}}
	roundTripped, err := jsonToBSON(bsonToJSONTyped(orderedDoc))
	if err != nil {
		t.Fatalf("roundtrip jsonToBSON: %v", err)
	}
	if !reflect.DeepEqual(roundTripped, orderedDoc) {
		t.Fatalf("roundtrip mismatch: got %#v want %#v", roundTripped, orderedDoc)
	}
}
