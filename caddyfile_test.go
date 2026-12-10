package reactivesql

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	"github.com/docup1/caddy-reactive-sql/internal/model"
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

func TestCaddyfileAdaptsReactiveSQLGlobalDefinitions(t *testing.T) {
	input := []byte(`{
 reactive_sql {
  database local {
   driver sqlite
   dsn ":memory:"
  }
  database primary {
   driver postgres
   dsn "postgres://user:pass@127.0.0.1/app?sslmode=disable"
   min_connections 0
  }
  model project {
   field id uuid {
    required
   }
   field title text {
    required
    min_length 1
    max_length 200
    pattern "^[a-z]+$"
   }
   field page int64 {
    default 1
    min 1
   }
  }
  resource project {
   key id uuid
  }
  cache_store local_cache {
   max_entries 12
   max_bytes 4096
  }
 }
}
:8080 {
 respond "ok"
}`)
	adapter := caddyconfig.GetAdapter("caddyfile")
	adapted, _, err := adapter.Adapt(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Apps map[string]json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(adapted, &config); err != nil {
		t.Fatal(err)
	}
	var app struct {
		Databases map[string]struct {
			Driver string `json:"driver"`
			Max    int    `json:"max_connections"`
			Min    *int   `json:"min_connections"`
		} `json:"databases"`
		Models map[string]struct {
			Fields []model.Field `json:"fields"`
		} `json:"models"`
		Resources   map[string]ResourceDefinition   `json:"resources"`
		CacheStores map[string]CacheStoreDefinition `json:"cache_stores"`
	}
	if err := json.Unmarshal(config.Apps[appModuleID], &app); err != nil {
		t.Fatal(err)
	}
	if app.Databases["local"].Driver != "sqlite" || app.Databases["local"].Max != 1 || app.Databases["primary"].Max != 30 || app.Databases["primary"].Min == nil || *app.Databases["primary"].Min != 0 {
		t.Fatalf("database definitions were not adapted: %+v", app.Databases)
	}
	if len(app.Models["project"].Fields) != 3 || len(app.Resources["project"].Keys) != 1 || app.CacheStores["local_cache"].MaxEntries != 12 {
		t.Fatalf("definitions missing from adapted app: %+v", app)
	}
}

func TestCaddyfileRejectsUnknownReactiveSQLGlobalOption(t *testing.T) {
	input := []byte(`{
 reactive_sql {
  unknown_option value
 }
}
:8080 { respond "ok" }`)
	if _, _, err := caddyconfig.GetAdapter("caddyfile").Adapt(input, nil); err == nil {
		t.Fatal("expected unknown global option to be rejected")
	}
}
