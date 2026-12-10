package reactivesql

import (
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func TestAppValidateConnectionLimits(t *testing.T) {
	tests := []struct {
		name    string
		app     App
		wantErr bool
	}{
		{name: "missing DSN", app: App{}, wantErr: true},
		{name: "valid defaults", app: App{DSN: "postgres://user:pass@localhost/db?sslmode=disable"}},
		{name: "minimum exceeds maximum", app: App{DSN: "postgres://user:pass@localhost/db", MaxConnections: 2, MinConnections: int32Pointer(3)}, wantErr: true},
		{name: "nonpositive timeout", app: App{DSN: "postgres://user:pass@localhost/db", ConnectTimeout: caddy.Duration(-time.Second)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.app.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error=%v wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestAppValidateNamedDatabasesAndModels(t *testing.T) {
	app := App{
		Databases: map[string]database.Config{
			"local":   {Driver: "sqlite", DSN: ":memory:"},
			"primary": {Driver: "postgres", DSN: "postgres://user:pass@localhost/db"},
		},
		Models: map[string]model.Model{
			"project": {Fields: []model.Field{{Name: "id", Type: "uuid", Required: true}}},
		},
	}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	if app.Databases["local"].MaxConnections != 1 || app.Databases["primary"].MaxConnections != 30 || app.Models["project"].Name != "project" {
		t.Fatalf("named definitions were not normalized: %+v %+v", app.Databases, app.Models)
	}
}

func TestAppValidateRejectsBadNamedDefinition(t *testing.T) {
	for _, app := range []App{
		{Databases: map[string]database.Config{"broken": {Driver: "mysql", DSN: "mysql://localhost/db"}}},
		{Databases: map[string]database.Config{"local": {Driver: "sqlite", DSN: ":memory:", MaxConnections: 2}}},
		{Models: map[string]model.Model{"bad": {Fields: []model.Field{{Name: "id", Type: "uuid", Required: true}}}}},
	} {
		if err := app.Validate(); err == nil {
			t.Fatalf("expected invalid app configuration: %+v", app)
		}
	}
}

func int32Pointer(value int32) *int32 { return &value }
