package params

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveQueryRejectsAmbiguousValues(t *testing.T) {
	r := httptest.NewRequest("GET", "/?id=1&id=2", nil)
	_, err := Resolve(r, []Param{{Source: "query.id", Type: "int64"}}, nil)
	if err == nil {
		t.Fatal("repeated query value must be rejected")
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
