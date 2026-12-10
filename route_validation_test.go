package reactivesql

import (
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func TestMatcherTargetsAcceptCaddyPointerMatchers(t *testing.T) {
	host := caddyhttp.MatchHost{"app.example.com"}
	path := caddyhttp.MatchPath{"/events"}
	route := caddyhttp.Route{MatcherSets: caddyhttp.MatcherSets{
		caddyhttp.MatcherSet{&host, &path},
	}}
	gotHosts, gotPaths := matcherTargets(route)
	if len(gotHosts) != 1 || gotHosts[0] != "app.example.com" {
		t.Fatalf("hosts=%v", gotHosts)
	}
	if len(gotPaths) != 1 || gotPaths[0] != "/events" {
		t.Fatalf("paths=%v", gotPaths)
	}
}
