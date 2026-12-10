package model

import (
	"encoding/json"
	"testing"
)

func TestNormalizeAppliesDefaultsAndPreservesExplicitZeroValues(t *testing.T) {
	model := Model{Name: "create", Fields: []Field{
		{Name: "page", Type: "int64", Default: json.RawMessage(`1`)},
		{Name: "active", Type: "bool", Required: true},
		{Name: "label", Type: "text", Required: true},
		{Name: "optional", Type: "text"},
	}}
	got, err := model.Normalize(map[string]any{"page": json.Number("0"), "active": false, "label": ""})
	if err != nil {
		t.Fatal(err)
	}
	if got["page"] != int64(0) || got["active"] != false || got["label"] != "" {
		t.Fatalf("values changed: %#v", got)
	}
	if _, exists := got["optional"]; exists {
		t.Fatalf("absent optional field must be omitted: %#v", got)
	}
	withDefault, err := model.Normalize(map[string]any{"active": true, "label": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if withDefault["page"] != int64(1) {
		t.Fatalf("default page=%#v", withDefault["page"])
	}
}

func TestNormalizeDistinguishesMissingNullAndNullable(t *testing.T) {
	model := Model{Name: "input", Fields: []Field{
		{Name: "required", Type: "text", Required: true, Nullable: true},
		{Name: "plain", Type: "text"},
	}}
	if _, err := model.Normalize(map[string]any{}); err == nil {
		t.Fatal("missing required value should fail even when nullable")
	}
	got, err := model.Normalize(map[string]any{"required": nil})
	if err != nil {
		t.Fatal(err)
	}
	if value, exists := got["required"]; !exists || value != nil {
		t.Fatalf("explicit null not preserved: %#v", got)
	}
	if _, err = (Model{Name: "not_nullable", Fields: []Field{{Name: "value", Type: "text", Required: true}}}).Normalize(map[string]any{"value": nil}); err == nil {
		t.Fatal("explicit null should fail without nullable")
	}
}

func TestNormalizeEnforcesUnicodeLengthPatternEnumAndNumericBounds(t *testing.T) {
	model := Model{Name: "bounded", Fields: []Field{
		{Name: "title", Type: "text", Required: true, MinLength: 2, MaxLength: 2, Pattern: `^🙂a$`},
		{Name: "count", Type: "int64", Required: true, Min: "0", Max: "10", Enum: []json.RawMessage{json.RawMessage(`0`), json.RawMessage(`10`)}},
	}}
	if _, err := model.Normalize(map[string]any{"title": "🙂a", "count": json.Number("10")}); err != nil {
		t.Fatal(err)
	}
	for _, input := range []map[string]any{
		{"title": "🙂", "count": json.Number("10")},
		{"title": "🙂a", "count": json.Number("11")},
		{"title": "🙂a", "count": json.Number("1")},
	} {
		if _, err := model.Normalize(input); err == nil {
			t.Fatalf("expected validation failure for %#v", input)
		}
	}
}

func TestValidateRejectsContradictoryOrInvalidSchemas(t *testing.T) {
	for _, model := range []Model{
		{Name: "bad", Fields: []Field{{Name: "x", Type: "text", MinLength: 5, MaxLength: 2}}},
		{Name: "bad", Fields: []Field{{Name: "x", Type: "bool", Min: "0"}}},
		{Name: "bad", Fields: []Field{{Name: "x", Type: "text", Pattern: "["}}},
		{Name: "bad", Fields: []Field{{Name: "x", Type: "int64", Default: json.RawMessage(`"no"`)}}},
		{Name: "bad", Fields: []Field{{Name: "x", Type: "text"}, {Name: "x", Type: "text"}}},
	} {
		if err := model.Validate(); err == nil {
			t.Fatalf("expected schema error: %+v", model)
		}
	}
}
