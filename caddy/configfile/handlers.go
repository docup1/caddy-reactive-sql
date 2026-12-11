package configfile

import (
	"fmt"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/handlers"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

func init() {
	directives := []struct {
		name   string
		parser httpcaddyfile.UnmarshalHandlerFunc
	}{
		{name: "sql_input", parser: parseSQLInput},
		{name: "sql_query", parser: parseSQLQuery},
		{name: "sql_transaction", parser: parseSQLTransaction},
		{name: "sql_sse", parser: parseSQLSSE},
		{name: "sql_cache", parser: parseSQLCache},
		{name: "sql_health", parser: parseHealth},
	}
	for _, directive := range directives {
		httpcaddyfile.RegisterHandlerDirective(directive.name, directive.parser)
	}
	// Each plugin directive is inserted immediately after route, so register
	// the desired order backwards to preserve SQL input before queries and
	// transaction wrappers when Caddy adapts ordinary handle blocks.
	for i := len(directives) - 1; i >= 0; i-- {
		httpcaddyfile.RegisterDirectiveOrder(directives[i].name, httpcaddyfile.After, "route")
	}
}

func parseSQLInput(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	if !h.NextArg() {
		return nil, h.ArgErr()
	}
	handler := &handlers.SQLInputHandler{Name: h.Val()}
	if h.NextArg() {
		return nil, h.ArgErr()
	}
	for h.NextBlock(0) {
		switch h.Val() {
		case "model":
			if err := singleArg(h.Dispenser, &handler.Model); err != nil {
				return nil, err
			}
		case "bind":
			binding, err := parseModelBinding(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Binds = append(handler.Binds, binding)
		default:
			return nil, h.Errf("unrecognized sql_input option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}

func parseSQLQuery(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	if !h.NextArg() {
		return nil, h.ArgErr()
	}
	handler := &handlers.SQLQueryHandler{Name: h.Val()}
	if h.NextArg() {
		return nil, h.ArgErr()
	}
	for h.NextBlock(0) {
		switch h.Val() {
		case "database":
			if err := singleArg(h.Dispenser, &handler.Database); err != nil {
				return nil, err
			}
		case "query":
			if err := singleArg(h.Dispenser, &handler.Query); err != nil {
				return nil, err
			}
		case "file":
			if err := singleArg(h.Dispenser, &handler.File); err != nil {
				return nil, err
			}
		case "bind":
			bind, err := parseSQLBind(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Binds = append(handler.Binds, bind)
		case "identifier":
			identifier, err := parseSQLIdentifier(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Identifiers = append(handler.Identifiers, identifier)
		case "result":
			if err := singleArg(h.Dispenser, &handler.ResultMode); err != nil {
				return nil, err
			}
		case "model":
			if err := singleArg(h.Dispenser, &handler.Model); err != nil {
				return nil, err
			}
		case "expose":
			var field string
			if err := singleArg(h.Dispenser, &field); err != nil {
				return nil, err
			}
			handler.Expose = append(handler.Expose, field)
		case "timeout":
			duration, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Timeout = caddyDuration(duration)
		case "retries":
			value, err := parseIntArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Retries = value
		case "invalidate":
			invalidation, err := parseInvalidation(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Invalidate = append(handler.Invalidate, invalidation)
		default:
			return nil, h.Errf("unrecognized sql_query option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}

func parseSQLTransaction(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &handlers.SQLTransactionHandler{Isolation: "read_committed", RollbackStatus: 400}
	for h.NextBlock(0) {
		switch h.Val() {
		case "database":
			if err := singleArg(h.Dispenser, &handler.Database); err != nil {
				return nil, err
			}
		case "isolation":
			if err := singleArg(h.Dispenser, &handler.Isolation); err != nil {
				return nil, err
			}
		case "read_only":
			value, err := parseBoolArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.ReadOnly = value
		case "timeout":
			duration, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Timeout = caddyDuration(duration)
		case "retries":
			value, err := parseIntArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Retries = value
		case "rollback_status":
			value, err := parseIntArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.RollbackStatus = value
		case "max_response_bytes":
			value, err := parseInt64Arg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.MaxResponseBytes = value
		case "route":
			if handler.Route != nil {
				return nil, h.Err("sql_transaction accepts exactly one route")
			}
			parsed, err := parseNestedSubroute(h)
			if err != nil {
				return nil, err
			}
			handler.Route = parsed
		default:
			return nil, h.Errf("unrecognized sql_transaction option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}

func parseSQLSSE(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &handlers.SQLSSEHandler{}
	for h.NextBlock(0) {
		switch h.Val() {
		case "database":
			if err := singleArg(h.Dispenser, &handler.Database); err != nil {
				return nil, err
			}
		case "resource":
			if err := singleArg(h.Dispenser, &handler.Resource); err != nil {
				return nil, err
			}
		case "key":
			binding, err := parseModelBinding(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Keys = append(handler.Keys, binding)
		case "query":
			if err := singleArg(h.Dispenser, &handler.Query); err != nil {
				return nil, err
			}
		case "file":
			if err := singleArg(h.Dispenser, &handler.File); err != nil {
				return nil, err
			}
		case "bind":
			bind, err := parseSQLBind(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Binds = append(handler.Binds, bind)
		case "identifier":
			identifier, err := parseSQLIdentifier(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Identifiers = append(handler.Identifiers, identifier)
		case "model":
			if err := singleArg(h.Dispenser, &handler.Model); err != nil {
				return nil, err
			}
		case "scope":
			if err := singleArg(h.Dispenser, &handler.Scope); err != nil {
				return nil, err
			}
		case "heartbeat":
			d, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Heartbeat = caddyDuration(d)
		case "debounce":
			d, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Debounce = caddyDuration(d)
		case "distinct":
			v, err := parseBoolArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Distinct = &v
		case "max_subscribers":
			v, err := parseIntArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.MaxSubscribers = v
		case "max_groups":
			v, err := parseIntArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.MaxGroups = v
		case "write_timeout":
			d, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.WriteTimeout = caddyDuration(d)
		case "max_duration":
			d, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			duration := caddyDuration(d)
			handler.MaxDuration = &duration
		default:
			return nil, h.Errf("unrecognized sql_sse option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}

func parseSQLCache(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &handlers.SQLCacheHandler{}
	for h.NextBlock(0) {
		switch h.Val() {
		case "database":
			if err := singleArg(h.Dispenser, &handler.Database); err != nil {
				return nil, err
			}
		case "store":
			if err := singleArg(h.Dispenser, &handler.Store); err != nil {
				return nil, err
			}
		case "ttl":
			d, err := parseDurationArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.TTL = caddyDuration(d)
		case "key":
			var key string
			if err := singleArg(h.Dispenser, &key); err != nil {
				return nil, err
			}
			handler.Keys = append(handler.Keys, key)
		case "access_key":
			if err := singleArg(h.Dispenser, &handler.AccessKey); err != nil {
				return nil, err
			}
		case "resource":
			args := h.RemainingArgs()
			if len(args) < 3 || (len(args)-1)%2 != 0 {
				return nil, h.ArgErr()
			}
			handler.Resource = args[0]
			for i := 1; i < len(args); i += 2 {
				handler.ResourceKeys = append(handler.ResourceKeys, params.Binding{Field: args[i], Source: args[i+1]})
			}
			consumeArgs(h.Dispenser, len(args))
		case "etag":
			if err := singleArg(h.Dispenser, &handler.ETag); err != nil {
				return nil, err
			}
		case "public":
			v, err := parseBoolArg(h.Dispenser)
			if err != nil {
				return nil, err
			}
			handler.Public = v
		case "route":
			if handler.Route != nil {
				return nil, h.Err("sql_cache accepts exactly one route")
			}
			parsed, err := parseNestedSubroute(h)
			if err != nil {
				return nil, err
			}
			handler.Route = parsed
		default:
			return nil, h.Errf("unrecognized sql_cache option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}

func parseModelBinding(d *caddyfile.Dispenser) (params.Binding, error) {
	if !d.NextArg() {
		return params.Binding{}, d.ArgErr()
	}
	binding := params.Binding{Field: d.Val()}
	if !d.NextArg() {
		return binding, d.ArgErr()
	}
	binding.Source = d.Val()
	if d.NextArg() {
		return binding, d.ArgErr()
	}
	return binding, nil
}

func parseSQLBind(d *caddyfile.Dispenser) (handlers.SQLBind, error) {
	if !d.NextArg() {
		return handlers.SQLBind{}, d.ArgErr()
	}
	bind := handlers.SQLBind{Name: d.Val()}
	if !d.NextArg() {
		return bind, d.ArgErr()
	}
	bind.Source = d.Val()
	if d.NextArg() {
		bind.Type = d.Val()
		if d.NextArg() {
			return bind, d.ArgErr()
		}
	}
	return bind, nil
}

func parseSQLIdentifier(d *caddyfile.Dispenser) (handlers.SQLIdentifier, error) {
	args := d.RemainingArgs()
	if len(args) < 3 {
		return handlers.SQLIdentifier{}, d.ArgErr()
	}
	identifier := handlers.SQLIdentifier{Name: args[0], Source: args[1], Allowed: append([]string(nil), args[2:]...)}
	consumeArgs(d, len(args))
	return identifier, nil
}

func parseInvalidation(d *caddyfile.Dispenser) (handlers.InvalidationSpec, error) {
	args := d.RemainingArgs()
	if len(args) < 2 {
		return handlers.InvalidationSpec{}, d.ArgErr()
	}
	spec := handlers.InvalidationSpec{Resource: args[0]}
	if args[1] == "all" {
		if len(args) != 2 {
			return spec, d.ArgErr()
		}
		spec.All = true
		consumeArgs(d, len(args))
		return spec, nil
	}
	if (len(args)-1)%2 != 0 {
		return spec, d.ArgErr()
	}
	for i := 1; i < len(args); i += 2 {
		spec.Keys = append(spec.Keys, params.Binding{Field: args[i], Source: args[i+1]})
	}
	consumeArgs(d, len(args))
	return spec, nil
}

func parseNestedSubroute(h httpcaddyfile.Helper) (*caddyhttp.Subroute, error) {
	parsed, err := httpcaddyfile.ParseSegmentAsSubroute(h.WithDispenser(h.Dispenser.NewFromNextSegment()))
	if err != nil {
		return nil, err
	}
	route, ok := parsed.(*caddyhttp.Subroute)
	if !ok {
		return nil, fmt.Errorf("expected Caddy subroute, got %T", parsed)
	}
	return route, nil
}

func singleArg(d *caddyfile.Dispenser, target *string) error {
	if !d.NextArg() {
		return d.ArgErr()
	}
	*target = d.Val()
	if d.NextArg() {
		return d.ArgErr()
	}
	return nil
}

func consumeArgs(d *caddyfile.Dispenser, count int) {
	for i := 0; i < count; i++ {
		d.NextArg()
	}
}

func parseHealth(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &handlers.HealthHandler{Check: "readiness"}
	for h.NextBlock(0) {
		switch h.Val() {
		case "check":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Check = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		case "database":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Databases = append(handler.Databases, h.Val())
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		default:
			return nil, h.Errf("unrecognized sql_health option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}
