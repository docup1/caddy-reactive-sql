package params

import (
	"net/http/httptest"
	"testing"
)

func TestOptionalBodyParameterAllowsAbsentBody(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	got, err := Resolve(r, []Param{{Source: "body.name", Type: "text", Optional: true}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != nil {
		t.Fatalf("got %#v, want one NULL value", got)
	}
}
