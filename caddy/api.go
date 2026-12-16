// Package reactivesql registers the Reactive SQL Caddy app and HTTP handlers.
package reactivesql

import (
	appmodule "github.com/docup1/caddy-reactive-sql/caddy/app"
	"github.com/docup1/caddy-reactive-sql/caddy/handlers"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
)

type App = appmodule.App
type JobDefinition = runtime.JobDefinition
type JobInvalidation = runtime.JobInvalidation
type CacheStoreDefinition = runtime.CacheStoreDefinition
type HealthHandler = handlers.HealthHandler
type InvalidationSpec = handlers.InvalidationSpec
type ResourceDefinition = runtime.ResourceDefinition
type ResourceKey = runtime.ResourceKey
type SQLBind = handlers.SQLBind
type SQLCacheHandler = handlers.SQLCacheHandler
type SQLIdentifier = handlers.SQLIdentifier
type SQLInputHandler = handlers.SQLInputHandler
type SQLQueryHandler = handlers.SQLQueryHandler
type SQLSSEHandler = handlers.SQLSSEHandler
type SQLTransactionHandler = handlers.SQLTransactionHandler
