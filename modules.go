package reactivesql

import "github.com/caddyserver/caddy/v2"

func init() {
	caddy.RegisterModule(App{})
	caddy.RegisterModule(SQLHandler{})
	caddy.RegisterModule(SSEHandler{})
	caddy.RegisterModule(HealthHandler{})
}
