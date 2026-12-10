package config

import "testing"

func TestValidateTargetsResolvesWithinSite(t *testing.T) {
	routes := []RouteTarget{
		{Hosts: []string{"app.example.com"}, Paths: []string{"/api/projects/stream"}, SSE: true},
		{Hosts: []string{"app.example.com"}, Paths: []string{"/api/create"}, Triggers: []string{"/api/projects/stream"}},
	}
	if err := ValidateTargets(routes); err != nil {
		t.Fatal(err)
	}
	routes[1].Hosts = []string{"other.example.com"}
	if err := ValidateTargets(routes); err == nil {
		t.Fatal("cross-site target must be rejected")
	}
}

func TestValidateTargetsRejectsUnknownAndAmbiguousPaths(t *testing.T) {
	if err := ValidateTargets([]RouteTarget{{Hosts: []string{"a"}, Paths: []string{"/x"}, Triggers: []string{"/missing"}}}); err == nil {
		t.Fatal("unknown path accepted")
	}
	routes := []RouteTarget{{Hosts: []string{"a"}, Paths: []string{"/x"}, SSE: true}, {Hosts: []string{"a"}, Paths: []string{"/x"}, SSE: true}}
	if err := ValidateTargets(routes); err == nil {
		t.Fatal("duplicate endpoint accepted")
	}
}

func TestValidateTargetsTreatsPathsCaseInsensitively(t *testing.T) {
	routes := []RouteTarget{{Hosts: []string{"APP.EXAMPLE.COM"}, Paths: []string{"/API/Events"}, SSE: true}, {Hosts: []string{"app.example.com"}, Triggers: []string{"/api/events"}}}
	if err := ValidateTargets(routes); err != nil {
		t.Fatal(err)
	}
}
