package reactivesql

import (
	"github.com/caddyserver/caddy/v2"
	appmodule "github.com/docup1/caddy-reactive-sql/caddy/app"
	_ "github.com/docup1/caddy-reactive-sql/caddy/configfile"
	"github.com/docup1/caddy-reactive-sql/caddy/handlers"
)

func init() {
	caddy.RegisterModule(appmodule.App{})
	caddy.RegisterModule(handlers.SQLInputHandler{})
	caddy.RegisterModule(handlers.SQLQueryHandler{})
	caddy.RegisterModule(handlers.SQLTransactionHandler{})
	caddy.RegisterModule(handlers.SQLSSEHandler{})
	caddy.RegisterModule(handlers.SQLCacheHandler{})
	caddy.RegisterModule(handlers.HealthHandler{})
}
