package reactivesql

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig"
)

func TestJobCaddyfileAdaptsCompositeKey(t *testing.T) {
	input := []byte(`{
 reactive_sql {
  database primary {
   driver sqlite
   dsn ":memory:"
  }
  resource game {
   key tenant int64
   key id int64
  }
  job timeouts {
   database primary
   interval 5s
   timeout 3s
   query "SELECT tenant_id, game_id FROM due_games"
   invalidate game {
    key tenant tenant_id
    key id game_id
   }
  }
 }
}
:8080 {
 respond "ok"
}`)
	adapted, _, err := caddyconfig.GetAdapter("caddyfile").Adapt(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	type jobConfig struct {
		Database   string `json:"database"`
		Query      string `json:"query"`
		Interval   int64  `json:"interval"`
		Timeout    int64  `json:"timeout"`
		Invalidate []struct {
			Resource string            `json:"resource"`
			Keys     map[string]string `json:"keys"`
		} `json:"invalidate"`
	}
	type appConfig struct {
		Jobs map[string]jobConfig `json:"jobs"`
	}
	var config struct {
		Apps map[string]appConfig `json:"apps"`
	}
	if err := json.Unmarshal(adapted, &config); err != nil {
		t.Fatal(err)
	}
	job := config.Apps["reactive_sql"].Jobs["timeouts"]
	if job.Database != "primary" || job.Interval != 5000000000 || job.Timeout != 3000000000 || len(job.Invalidate) != 1 || job.Invalidate[0].Resource != "game" || job.Invalidate[0].Keys["id"] != "game_id" || job.Invalidate[0].Keys["tenant"] != "tenant_id" {
		t.Fatalf("unexpected job: %+v", job)
	}
}

func TestJobConfigurationValidation(t *testing.T) {
	for _, tc := range []struct{ name, job string }{
		{"unknown database", `{"database":"missing","interval":"1s","query":"SELECT 1 AS id","invalidate":[{"resource":"game","keys":{"id":"id"}}]}`},
		{"unknown resource", `{"database":"primary","interval":"1s","query":"SELECT 1 AS id","invalidate":[{"resource":"missing","keys":{"id":"id"}}]}`},
		{"zero interval", `{"database":"primary","interval":"0s","query":"SELECT 1 AS id","invalidate":[{"resource":"game","keys":{"id":"id"}}]}`},
		{"negative timeout", `{"database":"primary","interval":"1s","timeout":"-1s","query":"SELECT 1 AS id","invalidate":[{"resource":"game","keys":{"id":"id"}}]}`},
		{"missing key", `{"database":"primary","interval":"1s","query":"SELECT 1 AS id","invalidate":[{"resource":"game","keys":{}}]}`},
		{"unknown key", `{"database":"primary","interval":"1s","query":"SELECT 1 AS id","invalidate":[{"resource":"game","keys":{"wrong":"id"}}]}`},
		{"dynamic bind", `{"database":"primary","interval":"1s","query":"SELECT :id AS id","invalidate":[{"resource":"game","keys":{"id":"id"}}]}`},
		{"multiple statements", `{"database":"primary","interval":"1s","query":"DELETE FROM games; SELECT 1 AS id","invalidate":[{"resource":"game","keys":{"id":"id"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var app App
			raw := `{"databases":{"primary":{"driver":"sqlite","dsn":":memory:"}},"resources":{"game":{"keys":[{"name":"id","type":"int64"}]}},"jobs":{"timeouts":` + tc.job + `}}`
			if err := json.Unmarshal([]byte(raw), &app); err != nil {
				t.Fatal(err)
			}
			if err := app.Validate(); err == nil {
				t.Fatal("expected invalid job to be rejected")
			}
		})
	}
}

func TestExampleJobCaddyfileAdapts(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost/example?sslmode=disable")
	input, err := os.ReadFile("../../examples/Caddyfile.jobs")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = caddyconfig.GetAdapter("caddyfile").Adapt(input, nil); err != nil {
		t.Fatal(err)
	}
}
