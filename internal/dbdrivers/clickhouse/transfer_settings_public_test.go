package clickhouse

import "testing"

func TestValidateTransferSettingsRejectsBeforeIO(t *testing.T) {
	for _, settings := range []map[string]string{{"readonly": "0"}, {"query": "SELECT 1"}, {"s3_access_key_id": "private"}, {"bad-name": "x"}, {"": "x"}} {
		if err := ValidateTransferSettings(settings); err == nil {
			t.Fatalf("accepted reserved or malformed settings: %v", settings)
		}
	}
	if err := ValidateTransferSettings(map[string]string{"format_csv_delimiter": ";", "max_block_size": "1000"}); err != nil {
		t.Fatal(err)
	}
}
