package reactivesql

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
)

func TestSQLQueryDatabaseContextValidation(t *testing.T) {
	cases := []struct {
		name    string
		route   string
		wantErr string
	}{
		{
			name: "query outside transaction requires database",
			route: `route {
 sql_query lookup {
  query "SELECT 1"
  result scalar
 }
}`,
			wantErr: `requires database`,
		},
		{
			name: "transaction supplies database",
			route: `sql_transaction {
 database local
 route {
  sql_query lookup {
   query "SELECT 1"
   result scalar
  }
 }
}`,
		},
		{
			name: "transaction rejects database override",
			route: `sql_transaction {
 database local
 route {
  sql_query lookup {
   database primary
   query "SELECT 1"
   result scalar
  }
 }
}`,
			wantErr: "does not match sql_transaction database",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := validateCaddyfileRoutes(test.route)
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

func validateCaddyfileRoutes(route string) error {
	input := []byte(`{
 reactive_sql {
  database local {
   driver sqlite
   dsn ":memory:"
  }
  database primary {
   driver sqlite
   dsn ":memory:"
  }
 }
}
:8080 {
` + route + `
}`)
	adapted, _, err := caddyconfig.GetAdapter("caddyfile").Adapt(input, nil)
	if err != nil {
		return err
	}
	var config caddy.Config
	if err := json.Unmarshal(adapted, &config); err != nil {
		return err
	}
	ctx, err := caddy.ProvisionContext(&config)
	if err != nil {
		return err
	}
	ctx, cancel := caddy.NewContext(ctx)
	defer cancel()
	module, err := ctx.App(appModuleID)
	if err != nil {
		return err
	}
	app, ok := module.(*App)
	if !ok {
		return fmt.Errorf("reactive_sql app has type %T", module)
	}
	if err := app.Start(); err != nil {
		_ = app.Stop()
		return err
	}
	return app.Stop()
}
