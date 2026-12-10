package result

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRowsPreserveNumbersAndNativeJSON(t *testing.T) {
	data, err := Encode([]Column{{Name: "count", Type: "int8"}, {Name: "price", Type: "numeric"}, {Name: "payload", Type: "jsonb"}}, [][]any{{int64(9223372036854775807), "12.30", json.RawMessage(`{"x":true}`)}}, "rows")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `[{"count":"9223372036854775807","payload":{"x":true},"price":"12.30"}]` {
		t.Fatalf("unexpected result %s", data)
	}
}
func TestDuplicateColumnsRejected(t *testing.T) {
	_, err := Encode([]Column{{Name: "a"}, {Name: "a"}}, [][]any{{1, 2}}, "rows")
	if err == nil {
		t.Fatal("duplicate names must be rejected")
	}
}
func TestResultShapes(t *testing.T) {
	if _, err := Encode([]Column{{Name: "x"}}, nil, "row"); err != ErrNotFound {
		t.Fatalf("expected not found: %v", err)
	}
	if _, err := Encode([]Column{{Name: "x"}}, [][]any{{1}, {2}}, "row"); err == nil {
		t.Fatal("multiple rows accepted")
	}
	got, err := Encode([]Column{{Name: "x"}}, [][]any{{nil}}, "scalar")
	if err != nil || string(got) != "null" {
		t.Fatalf("got %s %v", got, err)
	}
	got, err = Encode(nil, nil, "rows")
	if err != nil || strings.TrimSpace(string(got)) != "[]" {
		t.Fatalf("got %s %v", got, err)
	}
}

func TestResultLimits(t *testing.T) {
	if _, err := Encode([]Column{{Name: "value"}}, [][]any{{strings.Repeat("x", 4*1024*1024+1)}}, "rows"); err != ErrLimit {
		t.Fatalf("oversized result error=%v want ErrLimit", err)
	}
	rows := make([][]any, 10001)
	for i := range rows {
		rows[i] = []any{i}
	}
	if _, err := Encode([]Column{{Name: "value"}}, rows, "rows"); err != ErrLimit {
		t.Fatalf("too many rows error=%v want ErrLimit", err)
	}
}
