package reactivesql

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	_ "github.com/caddyserver/caddy/v2/modules/caddyhttp/headers"
	_ "github.com/caddyserver/caddy/v2/modules/metrics"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func TestCaddyfileAdaptsReactiveSQLHandlers(t *testing.T) {
	input := []byte(`{
 reactive_sql {
  database primary {
   driver postgres
   dsn "postgres://user:pass@127.0.0.1/app?sslmode=disable"
  }
  model project {
   field id int64 {
    required
   }
   field title text {
    required
   }
  }
  resource project {
   key id int64
  }
  cache_store local_cache {
   max_entries 12
   max_bytes 4096
  }
 }
}
localhost {
 @stream path_regexp project_stream ^/api/projects/([0-9]+)/stream$
 route {
  sql_input create_input {
   model project
   bind id literal.1
   bind title body.title
  }
  sql_transaction {
   database primary
   rollback_status 400
   route {
    sql_query created {
     query "INSERT INTO projects(id,title) VALUES (:id,:title) RETURNING id,title"
     bind id input.create_input.id
     bind title input.create_input.title
     result row
     model project
     invalidate project id result.created.id
     retries 2
    }
    respond "{http.vars.sql.created.json}" 201
   }
  }
  handle @stream {
   sql_sse {
    database primary
    resource project
    key id {http.regexp.project_stream.1}
    query "SELECT id,title FROM projects WHERE id=:id"
    bind id {http.regexp.project_stream.1} int64
    model project
    scope private
    max_duration 2m
   }
  }
  sql_cache {
   store local_cache
   database primary
   ttl 30s
   access_key {http.auth.user.id}
   resource project id query.id
   etag strong
   route {
    sql_query cached {
     query "SELECT id,title FROM {{identifier:table}} WHERE id=:id"
     identifier table query.table projects archived_projects
     bind id query.id int64
     result row
     model project
    }
    header Content-Type application/json
    respond "{http.vars.sql.cached.json}"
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
	if len(raw) == 0 || !strings.Contains(string(raw), `"databases"`) {
		t.Fatalf("reactive_sql app missing from adapted config: %s", adapted)
	}
	httpRaw := string(cfg.AppsRaw["http"])
	for _, expected := range []string{`"handler":"sql_input"`, `"handler":"sql_query"`, `"handler":"sql_transaction"`, `"handler":"sql_sse"`, `"handler":"sql_cache"`, `"handler":"sql_health"`, `"rollback_status":400`, `"retries":2`, `{{identifier:table}}`, `"allowed":["projects","archived_projects"]`} {
		if !strings.Contains(httpRaw, expected) {
			t.Fatalf("missing %s from adapted HTTP config: %s", expected, httpRaw)
		}
	}
	if inputIndex, transactionIndex := strings.Index(httpRaw, `"handler":"sql_input"`), strings.Index(httpRaw, `"handler":"sql_transaction"`); inputIndex < 0 || transactionIndex < 0 || inputIndex > transactionIndex {
		t.Fatalf("Caddyfile directive order must run sql_input before sql_transaction: input=%d transaction=%d", inputIndex, transactionIndex)
	}
}

func TestExampleCaddyfilesAdaptAndValidate(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@127.0.0.1/app?sslmode=disable")
	t.Setenv("SQLITE_DSN", "file:/tmp/reactive-sql-example.db")
	adapter := caddyconfig.GetAdapter("caddyfile")
	for _, path := range []string{"../../examples/Caddyfile", "../../examples/Caddyfile.sqlite"} {
		t.Run(path, func(t *testing.T) {
			input, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			adapted, _, err := adapter.Adapt(input, nil)
			if err != nil {
				t.Fatal(err)
			}
			var config caddy.Config
			if err := json.Unmarshal(adapted, &config); err != nil {
				t.Fatal(err)
			}
			httpRaw := string(config.AppsRaw["http"])
			if inputIndex, transactionIndex := strings.Index(httpRaw, `"handler":"sql_input"`), strings.Index(httpRaw, `"handler":"sql_transaction"`); inputIndex < 0 || transactionIndex < 0 || inputIndex > transactionIndex {
				t.Fatalf("%s adapts sql_transaction before sql_input: input=%d transaction=%d", path, inputIndex, transactionIndex)
			}
			if err := caddy.Validate(&config); err != nil {
				t.Fatalf("Caddy rejected adapted example: %v", err)
			}
		})
	}
}

func TestCaddyModulesAreRegistered(t *testing.T) {
	for _, id := range []string{"reactive_sql", "http.handlers.sql_input", "http.handlers.sql_query", "http.handlers.sql_transaction", "http.handlers.sql_sse", "http.handlers.sql_cache", "http.handlers.sql_health"} {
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
