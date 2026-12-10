package params

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestResolveNestedBodyAndQueryParameters(t *testing.T) {
	r := httptest.NewRequest("POST", "/?page=12", strings.NewReader(`{"project":{"name":"Alpha"}}`))
	got, err := Resolve(r, []Param{{Source: "body.project.name", Type: "text"}, {Source: "query.page", Type: "int64"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "Alpha" || got[1] != int64(12) {
		t.Fatalf("got %#v", got)
	}
}

func TestResolveQueryRejectsAmbiguousValues(t *testing.T) {
	r := httptest.NewRequest("GET", "/?id=1&id=2", nil)
	_, err := Resolve(r, []Param{{Source: "query.id", Type: "int64"}}, nil)
	if err == nil {
		t.Fatal("repeated query value must be rejected")
	}
}

func TestResolveOptionalBodyWithNilRequestBody(t *testing.T) {
	parsedURL, err := url.Parse("/events")
	if err != nil {
		t.Fatal(err)
	}
	r := &http.Request{Method: http.MethodGet, URL: parsedURL, Header: make(http.Header)}
	got, err := Resolve(r, []Param{{Source: "body.value", Type: "text", Optional: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != nil {
		t.Fatalf("optional body value=%#v, want nil", got)
	}
}

func TestResolveTypedBodyAndOptional(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"O'Reilly","active":true}`))
	got, err := Resolve(r, []Param{{Source: "body.name", Type: "text"}, {Source: "body.active", Type: "bool"}, {Source: "query.missing", Type: "text", Optional: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != "O'Reilly" || got[1] != true || got[2] != nil {
		t.Fatalf("unexpected values: %#v", got)
	}
}

func TestResolveUsesTypedPlaceholderValue(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	got, err := Resolve(r, []Param{{Source: "{auth.user.id}", Type: "uuid"}, {Source: "{auth.tenant.number}", Type: "int64"}}, func(name string) (any, bool) {
		if name == "auth.tenant.number" {
			return int64(42), true
		}
		if name != "auth.user.id" {
			t.Fatalf("unexpected placeholder name=%q", name)
		}
		return "123e4567-e89b-12d3-a456-426614174000", true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "123e4567-e89b-12d3-a456-426614174000" || got[1] != int64(42) {
		t.Fatalf("placeholder result=%#v", got)
	}
	_, err = Resolve(r, []Param{{Source: "{auth.user.id}", Type: "uuid"}}, func(string) (any, bool) { return nil, false })
	if err == nil {
		t.Fatal("missing required placeholder was accepted")
	}
}
