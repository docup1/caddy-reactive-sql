package reactivesql

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
)

func TestCaddyfileAdaptsPostgresAndSQLHandler(t *testing.T) {
	input := []byte(`{
 postgres {
  dsn "postgres://user:pass@127.0.0.1/app?sslmode=disable"
  max_connections 12
  min_connections 1
 }
}
localhost {
 route /api/* {
  handle /api/read {
   sql {
    query "SELECT $1::text"
    param {http.auth.user.id} uuid
    param body.name text
    result scalar
    status 201
    trigger /api/events
    transaction {
     isolation serializable
     read_only true
     timeout 1s
     retries 2
    }
   }
  }
  handle /api/events {
   sql_sse {
    query "SELECT $1::text AS value"
    param query.tenant text optional
    scope shared
    heartbeat 5s
    debounce 50ms
    distinct false
    max_subscribers 20
    max_groups 10
    write_timeout 3s
    max_duration 2m
   }
  }
  handle /health/ready {
   sql_health {
    check readiness
   }
  }
 }
}`)
	adapter := caddyconfig.GetAdapter("caddyfile")
	if adapter == nil {
		t.Fatal("Caddyfile adapter is unavailable")
	}
	adapted, _, err := adapter.Adapt(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cfg caddy.Config
	if err = json.Unmarshal(adapted, &cfg); err != nil {
		t.Fatal(err)
	}
	raw := cfg.AppsRaw[appModuleID]
	if len(raw) == 0 || !strings.Contains(string(raw), `"max_connections":12`) {
		t.Fatalf("postgres app missing from adapted config: %s", adapted)
	}
	httpRaw := string(cfg.AppsRaw["http"])
	if !strings.Contains(httpRaw, `"handler":"sql"`) || !strings.Contains(httpRaw, `"result":"scalar"`) || !strings.Contains(httpRaw, `"handler":"sql_sse"`) || !strings.Contains(httpRaw, `"handler":"sql_health"`) || !strings.Contains(httpRaw, `"isolation":"serializable"`) || !strings.Contains(httpRaw, `"distinct":false`) {
		t.Fatalf("SQL handler missing from adapted HTTP config: %s", httpRaw)
	}
}

func TestCaddyModulesAreRegistered(t *testing.T) {
	for _, id := range []string{"reactive_sql", "http.handlers.sql", "http.handlers.sql_sse", "http.handlers.sql_health"} {
		if _, err := caddy.GetModule(id); err != nil {
			t.Errorf("module %s not registered: %v", id, err)
		}
	}
}
