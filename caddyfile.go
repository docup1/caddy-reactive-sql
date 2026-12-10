package reactivesql

import (
	"strconv"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func init() {
	httpcaddyfile.RegisterGlobalOption("postgres", parsePostgres)
	httpcaddyfile.RegisterHandlerDirective("sql", parseSQL)
	httpcaddyfile.RegisterHandlerDirective("sql_sse", parseSSE)
	httpcaddyfile.RegisterDirectiveOrder("sql", httpcaddyfile.After, "route")
	httpcaddyfile.RegisterDirectiveOrder("sql_sse", httpcaddyfile.After, "route")
}
func parsePostgres(d *caddyfile.Dispenser, _ any) (any, error) {
	d.Next()
	app := new(App)
	for d.NextBlock(0) {
		switch d.Val() {
		case "dsn":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			app.DSN = d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
		case "max_connections":
			v, e := parseIntArg(d)
			if e != nil {
				return nil, e
			}
			app.MaxConnections = int32(v)
		case "min_connections":
			v, e := parseIntArg(d)
			if e != nil {
				return nil, e
			}
			value := int32(v)
			app.MinConnections = &value
		case "connect_timeout":
			v, e := parseDurationArg(d)
			if e != nil {
				return nil, e
			}
			app.ConnectTimeout = caddyDuration(v)
		default:
			return nil, d.Errf("unrecognized postgres option %q", d.Val())
		}
	}
	if err := app.Validate(); err != nil {
		return nil, d.Errf("invalid postgres configuration: %v", err)
	}
	return httpcaddyfile.App{Name: appModuleID, Value: caddyconfig.JSON(app, nil)}, nil
}
func parseSQL(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &SQLHandler{Result: "rows"}
	for h.NextBlock(0) {
		switch h.Val() {
		case "query":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Query = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "param":
			p, err := parseParam(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Params = append(handler.Params, p)
		case "result":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Result = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "status":
			v, e := parseIntArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.Status = v
		case "trigger":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Triggers = append(handler.Triggers, h.Val())
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "transaction":
			if err := parseTransaction(h.Dispenser.Nesting(), h.Dispenser, &handler.Transaction); err != nil {
				return nil, err
			}
		default:
			return nil, h.Errf("unrecognized sql option %q", h.Val())
		}
	}
	if err := handler.Validate(); err != nil {
		return nil, h.Errf("invalid sql handler: %v", err)
	}
	return handler, nil
}
func parseSSE(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	distinct := true
	handler := &SSEHandler{Scope: "private", Heartbeat: caddyDuration(30 * time.Second), Debounce: caddyDuration(100 * time.Millisecond), Distinct: &distinct, MaxSubscribers: 1000, MaxGroups: 500, WriteTimeout: caddyDuration(10 * time.Second), MaxDuration: durationPointer(5 * time.Minute)}
	for h.NextBlock(0) {
		switch h.Val() {
		case "query":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Query = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "param":
			p, err := parseParam(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Params = append(handler.Params, p)
		case "scope":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Scope = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "heartbeat":
			v, e := parseDurationArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.Heartbeat = caddyDuration(v)
		case "debounce":
			v, e := parseDurationArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.Debounce = caddyDuration(v)
		case "distinct":
			v, e := parseBoolArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.Distinct = &v
		case "max_subscribers":
			v, e := parseIntArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.MaxSubscribers = v
		case "max_groups":
			v, e := parseIntArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.MaxGroups = v
		case "write_timeout":
			v, e := parseDurationArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			handler.WriteTimeout = caddyDuration(v)
		case "max_duration":
			v, e := parseDurationArg(h.Dispenser)
			if e != nil {
				return nil, e
			}
			if v <= 0 {
				return nil, h.Err("max_duration must be positive")
			}
			d := caddyDuration(v)
			handler.MaxDuration = &d
		default:
			return nil, h.Errf("unrecognized sql_sse option %q", h.Val())
		}
	}
	if err := handler.Validate(); err != nil {
		return nil, h.Errf("invalid sql_sse handler: %v", err)
	}
	return handler, nil
}
func parseParam(d *caddyfile.Dispenser) (Param, error) {
	if !d.NextArg() {
		return Param{}, d.ArgErr()
	}
	p := Param{Source: d.Val()}
	if !d.NextArg() {
		return Param{}, d.ArgErr()
	}
	p.Type = d.Val()
	if d.NextArg() {
		if d.Val() != "optional" {
			return Param{}, d.ArgErr()
		}
		p.Optional = true
		if d.NextArg() {
			return Param{}, d.ArgErr()
		}
	}
	return p, nil
}
func parseTransaction(level int, d *caddyfile.Dispenser, tx *TransactionConfig) error {
	for d.NextBlock(level) {
		switch d.Val() {
		case "isolation":
			if !d.NextArg() {
				return d.ArgErr()
			}
			tx.Isolation = d.Val()
			if d.NextArg() {
				return d.ArgErr()
			}
		case "read_only":
			v, e := parseBoolArg(d)
			if e != nil {
				return e
			}
			tx.ReadOnly = v
		case "timeout":
			v, e := parseDurationArg(d)
			if e != nil {
				return e
			}
			tx.Timeout = caddyDuration(v)
		case "retries":
			v, e := parseIntArg(d)
			if e != nil {
				return e
			}
			tx.Retries = v
		default:
			return d.Errf("unrecognized transaction option %q", d.Val())
		}
	}
	return nil
}
func parseIntArg(d *caddyfile.Dispenser) (int, error) {
	if !d.NextArg() {
		return 0, d.ArgErr()
	}
	v, e := strconv.Atoi(d.Val())
	if e != nil {
		return 0, d.Errf("invalid integer: %v", e)
	}
	if d.NextArg() {
		return 0, d.ArgErr()
	}
	return v, nil
}
func parseBoolArg(d *caddyfile.Dispenser) (bool, error) {
	if !d.NextArg() {
		return false, d.ArgErr()
	}
	v, e := strconv.ParseBool(d.Val())
	if e != nil {
		return false, d.Errf("invalid boolean: %v", e)
	}
	if d.NextArg() {
		return false, d.ArgErr()
	}
	return v, nil
}
func parseDurationArg(d *caddyfile.Dispenser) (time.Duration, error) {
	if !d.NextArg() {
		return 0, d.ArgErr()
	}
	v, e := time.ParseDuration(d.Val())
	if e != nil {
		return 0, d.Errf("invalid duration: %v", e)
	}
	if d.NextArg() {
		return 0, d.ArgErr()
	}
	return v, nil
}
func caddyDuration(d time.Duration) caddy.Duration { return caddy.Duration(d) }

func durationPointer(d time.Duration) *caddy.Duration { value := caddyDuration(d); return &value }
