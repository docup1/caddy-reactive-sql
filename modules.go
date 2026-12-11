package reactivesql

import "github.com/caddyserver/caddy/v2"

func init() {
	caddy.RegisterModule(App{})
	caddy.RegisterModule(SQLInputHandler{})
	caddy.RegisterModule(SQLQueryHandler{})
	caddy.RegisterModule(SQLTransactionHandler{})
	caddy.RegisterModule(SQLSSEHandler{})
	caddy.RegisterModule(SQLCacheHandler{})
	caddy.RegisterModule(HealthHandler{})
}
