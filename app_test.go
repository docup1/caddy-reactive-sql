package reactivesql

import (
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func TestAppValidateNamedDatabaseDefaultsAndLimits(t *testing.T) {
	good := database.Config{Driver: "postgres", DSN: "postgres://user:pass@localhost/db?sslmode=disable"}
	app := App{Databases: map[string]database.Config{"primary": good}}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	resolved := app.Databases["primary"]
	if resolved.MaxConnections != 30 || resolved.MinConnections == nil || *resolved.MinConnections != 2 || resolved.ConnectTimeout != 5*time.Second {
		t.Fatalf("unexpected PostgreSQL defaults: %+v", resolved)
	}
	for name, cfg := range map[string]database.Config{
		"minimum exceeds maximum": {Driver: "postgres", DSN: "postgres://user:pass@localhost/db", MaxConnections: 2, MinConnections: intPointer(3)},
		"nonpositive timeout":     {Driver: "postgres", DSN: "postgres://user:pass@localhost/db", ConnectTimeout: -time.Second},
		"unknown driver":          {Driver: "mysql", DSN: "mysql://localhost/db"},
	} {
		t.Run(name, func(t *testing.T) {
			testApp := App{Databases: map[string]database.Config{"primary": cfg}}
			if err := testApp.Validate(); err == nil {
				t.Fatal("expected invalid database configuration")
			}
		})
	}
}

func TestAppValidateNamedDatabasesModelsResourcesAndCacheStores(t *testing.T) {
	app := App{
		Databases: map[string]database.Config{
			"local":   {Driver: "sqlite", DSN: ":memory:"},
			"primary": {Driver: "postgres", DSN: "postgres://user:pass@localhost/db"},
		},
		Models: map[string]model.Model{
			"project": {Fields: []model.Field{{Name: "id", Type: "uuid", Required: true}}},
		},
		Resources:   map[string]ResourceDefinition{"project": {Keys: []ResourceKey{{Name: "id", Type: "uuid"}}}},
		CacheStores: map[string]CacheStoreDefinition{"local_cache": {}},
	}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	if app.Databases["local"].MaxConnections != 1 || app.Databases["primary"].MaxConnections != 30 || app.Models["project"].Name != "project" {
		t.Fatalf("named definitions were not normalized: %+v %+v", app.Databases, app.Models)
	}
	if store := app.CacheStores["local_cache"]; store.MaxEntries != 1000 || store.MaxBytes != 64<<20 || store.Algorithm != "lru" {
		t.Fatalf("cache defaults were not normalized: %+v", store)
	}
}

func TestAppValidateRejectsInvalidNamedDefinitions(t *testing.T) {
	for _, app := range []App{
		{},
		{Databases: map[string]database.Config{"broken": {Driver: "mysql", DSN: "mysql://localhost/db"}}},
		{Databases: map[string]database.Config{"local": {Driver: "sqlite", DSN: ":memory:", MaxConnections: 2}}},
		{Models: map[string]model.Model{"bad": {Fields: []model.Field{{Name: "id", Type: "uuid", Required: true}}}}},
		{Databases: map[string]database.Config{"local": {Driver: "sqlite", DSN: ":memory:"}}, Resources: map[string]ResourceDefinition{"bad": {Keys: []ResourceKey{{Name: "id", Type: "unsupported"}}}}},
		{Databases: map[string]database.Config{"local": {Driver: "sqlite", DSN: ":memory:"}}, CacheStores: map[string]CacheStoreDefinition{"broken": {MaxEntries: -1}}},
	} {
		if err := app.Validate(); err == nil {
			t.Fatalf("expected invalid app configuration: %+v", app)
		}
	}
}

func TestAppModuleRegistered(t *testing.T) {
	if _, err := caddy.GetModule(appModuleID); err != nil {
		t.Fatal(err)
	}
}

func intPointer(value int) *int { return &value }
