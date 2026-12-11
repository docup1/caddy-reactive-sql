package reactivesql

import (
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/database"
)

func TestSQLQueryDatabaseContextValidation(t *testing.T) {
	query := func(name, db string) *SQLQueryHandler {
		return &SQLQueryHandler{Name: name, Database: db, Query: "SELECT 1", ResultMode: "scalar", query: "SELECT 1"}
	}
	tests := []struct {
		name    string
		routes  caddyhttp.RouteList
		wantErr string
	}{
		{
			name:    "query outside transaction requires database",
			routes:  caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{query("lookup", "")}}},
			wantErr: "requires database",
		},
		{
			name: "transaction supplies database",
			routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{
				&SQLTransactionHandler{Database: "local", Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{query("lookup", "")}}}}},
			}}},
		},
		{
			name: "transaction rejects database override",
			routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{
				&SQLTransactionHandler{Database: "local", Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{query("lookup", "primary")}}}}},
			}}},
			wantErr: "does not match sql_transaction database",
		},
	}
	app := &App{Databases: map[string]database.Config{
		"local":   {Driver: "sqlite"},
		"primary": {Driver: "postgres"},
	}}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := app.validateRouteList(test.routes, "", "")
			if test.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error=%v want substring %q", err, test.wantErr)
			}
		})
	}
}
