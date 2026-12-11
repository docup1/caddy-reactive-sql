package database

import "testing"

func TestRewriteIdentifiersQuotesAllowlistedNames(t *testing.T) {
	query := `SELECT id FROM {{identifier:table}} WHERE note='{{identifier:table}}' -- {{identifier:table}}
/* {{identifier:table}} */ AND id IN (SELECT id FROM {{identifier:table}})`
	allowlist := map[string][]string{"table": {"public.projects", "public.archived_projects"}}
	got, err := RewriteIdentifiers(query, allowlist, map[string]string{"table": "public.projects"})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT id FROM "public"."projects" WHERE note='{{identifier:table}}' -- {{identifier:table}}
/* {{identifier:table}} */ AND id IN (SELECT id FROM "public"."projects")`
	if got != want {
		t.Fatalf("rewritten SQL:\n%s\nwant:\n%s", got, want)
	}
}

func TestRewriteIdentifiersRejectsUnconfiguredOrUnsafeNames(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		allowlist map[string][]string
		values    map[string]string
	}{
		{name: "unknown marker", query: "SELECT * FROM {{identifier:table}}"},
		{name: "missing marker", query: "SELECT 1", allowlist: map[string][]string{"table": {"projects"}}, values: map[string]string{"table": "projects"}},
		{name: "unlisted runtime value", query: "SELECT * FROM {{identifier:table}}", allowlist: map[string][]string{"table": {"projects"}}, values: map[string]string{"table": "users"}},
		{name: "unsafe configured value", query: "SELECT * FROM {{identifier:table}}", allowlist: map[string][]string{"table": {"projects; DROP TABLE users"}}, values: map[string]string{"table": "projects; DROP TABLE users"}},
		{name: "malformed marker", query: "SELECT * FROM {{identifier:table"},
		{name: "unconfigured bind", query: "SELECT * FROM {{identifier:table}}", allowlist: map[string][]string{"table": {"projects"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := RewriteIdentifiers(test.query, test.allowlist, test.values); err == nil {
				t.Fatal("expected identifier validation error")
			}
		})
	}
}

func TestRewriteIdentifiersIgnoresMarkersInSQLLiteralsAndComments(t *testing.T) {
	query := `SELECT '{{identifier:missing}}' AS value -- {{identifier:missing}}
/* {{identifier:missing}} */`
	got, err := RewriteIdentifiers(query, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != query {
		t.Fatalf("SQL text changed: %q", got)
	}
}
