package params

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func TestResolveModelSupportsBodyQueryHeaderLiteralPlaceholderAndPriorValues(t *testing.T) {
	request := httptest.NewRequest("POST", "/?page=0", strings.NewReader(`{"project":{"title":"x'); DROP TABLE t; --"},"enabled":false}`))
	request.Header.Add("X-Trace", "trace-1")
	schema := model.Model{Name: "request", Fields: []model.Field{
		{Name: "title", Type: "text", Required: true},
		{Name: "page", Type: "int64", Required: true},
		{Name: "enabled", Type: "bool", Required: true},
		{Name: "trace", Type: "text", Required: true},
		{Name: "owner", Type: "uuid", Required: true},
		{Name: "source_id", Type: "int64", Required: true},
		{Name: "note", Type: "int64", Required: true},
		{Name: "optional", Type: "text", Nullable: true},
	}}
	sources := NewSourceContext()
	if err := sources.SetInput("previous", map[string]any{"id": int64(41)}); err != nil {
		t.Fatal(err)
	}
	if err := sources.SetResult("lookup", map[string]any{"id": int64(42)}); err != nil {
		t.Fatal(err)
	}
	bindings := []Binding{
		{Field: "title", Source: "body.project.title"},
		{Field: "page", Source: "query.page"},
		{Field: "enabled", Source: "body.enabled"},
		{Field: "trace", Source: "header.X-Trace"},
		{Field: "owner", Source: "literal.123e4567-e89b-12d3-a456-426614174000"},
		{Field: "source_id", Source: "input.previous.id"},
		{Field: "note", Source: "result.lookup.id"},
		{Field: "optional", Source: "{auth.user.id}"},
	}
	got, err := sources.ResolveModel(request, schema, bindings, func(name string) (any, bool) {
		return "123e4567-e89b-12d3-a456-426614174001", name == "auth.user.id"
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["title"] != `x'); DROP TABLE t; --` || got["page"] != int64(0) || got["enabled"] != false || got["source_id"] != int64(41) || got["note"] != int64(42) {
		t.Fatalf("unexpected resolved values: %#v", got)
	}
	if got["optional"] != "123e4567-e89b-12d3-a456-426614174001" {
		t.Fatalf("placeholder not resolved: %#v", got["optional"])
	}
}

func TestResolveModelReadsAndRestoresBodyOnlyOnce(t *testing.T) {
	request := httptest.NewRequest("POST", "/", strings.NewReader(`{"id":7}`))
	sources := NewSourceContext()
	schema := model.Model{Name: "one", Fields: []model.Field{{Name: "id", Type: "int64", Required: true}}}
	bindings := []Binding{{Field: "id", Source: "body.id"}}
	for i := 0; i < 2; i++ {
		got, err := sources.ResolveModel(request, schema, bindings, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got["id"] != int64(7) {
			t.Fatalf("iteration %d: id=%#v", i, got["id"])
		}
	}
	var restored map[string]any
	decoder := json.NewDecoder(request.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&restored); err != nil || restored["id"] != json.Number("7") {
		t.Fatalf("body was not restored: value=%#v err=%v", restored, err)
	}
}

func TestResolveModelRejectsAmbiguousAndInvalidSources(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		head []string
		src  string
	}{
		{name: "duplicate query", url: "/?id=1&id=2", src: "query.id"},
		{name: "duplicate header", url: "/", head: []string{"a", "b"}, src: "header.X-Id"},
		{name: "unsupported source", url: "/", src: "env.SECRET"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", tc.url, nil)
			for _, value := range tc.head {
				request.Header.Add("X-Id", value)
			}
			resolver := NewSourceContext()
			model := model.Model{Name: "test", Fields: []model.Field{{Name: "id", Type: "text", Required: true}}}
			if _, err := resolver.ResolveModel(request, model, []Binding{{Field: "id", Source: tc.src}}, nil); err == nil {
				t.Fatal("expected source resolution failure")
			}
		})
	}
}

func TestResolveModelRejectsOversizeAndNonObjectJSON(t *testing.T) {
	for _, body := range []string{strings.Repeat("x", 1048577), `[]`, `null`, `{"x":1} {"y":2}`} {
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		resolver := NewSourceContext()
		schema := model.Model{Name: "test", Fields: []model.Field{{Name: "x", Type: "text"}}}
		_, err := resolver.ResolveModel(request, schema, []Binding{{Field: "x", Source: "body.x"}}, nil)
		if err == nil {
			t.Fatalf("expected body error for %q", body[:min(10, len(body))])
		}
	}
}
