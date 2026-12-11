// Package runtime contains the contracts shared by the Caddy app and handlers.
package runtime

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/observability"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/sqlcache"
)

const AppModuleID = "reactive_sql"

var modelNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

func ValidName(value string) bool { return modelNamePattern.MatchString(value) }

func NormalizeResourceSite(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	return strings.TrimSuffix(host, ".")
}

type ResourceDefinition struct {
	Name string        `json:"-"`
	Keys []ResourceKey `json:"keys"`
}

type ResourceKey struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type CacheStoreDefinition struct {
	MaxEntries int    `json:"max_entries,omitempty"`
	MaxBytes   int64  `json:"max_bytes,omitempty"`
	Algorithm  string `json:"algorithm,omitempty"`
}

type Invalidation struct {
	Resource string
	Keys     map[string]any
	All      bool
}

// Application is the runtime surface SQL handlers need from the Caddy app.
type Application interface {
	Database(string) *sql.DB
	DatabaseConfig(string) (database.Config, bool)
	Model(string) (model.Model, bool)
	Resource(string) (ResourceDefinition, bool)
	CacheStore(string) *sqlcache.Store
	PingDatabases(context.Context, []string) error
	IsReady() bool
	Metrics() *observability.Metrics
	Scheduler() *registry.Scheduler
	ResourceFingerprint(string, map[string]any) (string, error)
	RegisterResourceSubscription(string, string, *http.Request, map[string]any) (string, func(), error)
	ApplyInvalidations(*http.Request, string, []Invalidation)
	InvalidateCacheTags([]string)
}
