package reactivesql

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func init() {
	httpcaddyfile.RegisterGlobalOption("reactive_sql", parseReactiveSQL)
	httpcaddyfile.RegisterGlobalOption("postgres", parsePostgres)
	httpcaddyfile.RegisterHandlerDirective("sql", parseSQL)
	httpcaddyfile.RegisterHandlerDirective("sql_sse", parseSSE)
	httpcaddyfile.RegisterDirectiveOrder("sql", httpcaddyfile.After, "route")
	httpcaddyfile.RegisterDirectiveOrder("sql_sse", httpcaddyfile.After, "route")
}

func parseReactiveSQL(d *caddyfile.Dispenser, _ any) (any, error) {
	d.Next()
	app := &App{Databases: make(map[string]database.Config), Models: make(map[string]model.Model), Resources: make(map[string]ResourceDefinition), CacheStores: make(map[string]CacheStoreDefinition)}
	for d.NextBlock(0) {
		switch d.Val() {
		case "database":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			name := d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
			if _, exists := app.Databases[name]; exists {
				return nil, d.Errf("duplicate database %q", name)
			}
			cfg, err := parseDatabaseDefinition(d, name)
			if err != nil {
				return nil, err
			}
			app.Databases[name] = cfg
		case "model":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			name := d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
			if _, exists := app.Models[name]; exists {
				return nil, d.Errf("duplicate model %q", name)
			}
			definition, err := parseModelDefinition(d, name)
			if err != nil {
				return nil, err
			}
			app.Models[name] = definition
		case "resource":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			name := d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
			if _, exists := app.Resources[name]; exists {
				return nil, d.Errf("duplicate resource %q", name)
			}
			resource, err := parseResourceDefinition(d, name)
			if err != nil {
				return nil, err
			}
			app.Resources[name] = resource
		case "cache_store":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			name := d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
			if _, exists := app.CacheStores[name]; exists {
				return nil, d.Errf("duplicate cache_store %q", name)
			}
			store, err := parseCacheStoreDefinition(d)
			if err != nil {
				return nil, err
			}
			app.CacheStores[name] = store
		default:
			return nil, d.Errf("unrecognized reactive_sql option %q", d.Val())
		}
	}
	if err := app.Validate(); err != nil {
		return nil, d.Errf("invalid reactive_sql configuration: %v", err)
	}
	return httpcaddyfile.App{Name: appModuleID, Value: caddyconfig.JSON(app, nil)}, nil
}

func parseDatabaseDefinition(d *caddyfile.Dispenser, name string) (database.Config, error) {
	cfg := database.Config{Name: name}
	level := d.Nesting()
	for d.NextBlock(level) {
		switch d.Val() {
		case "driver":
			if !d.NextArg() {
				return cfg, d.ArgErr()
			}
			cfg.Driver = d.Val()
			if d.NextArg() {
				return cfg, d.ArgErr()
			}
		case "dsn":
			if !d.NextArg() {
				return cfg, d.ArgErr()
			}
			cfg.DSN = d.Val()
			if d.NextArg() {
				return cfg, d.ArgErr()
			}
		case "max_connections":
			v, err := parseIntArg(d)
			if err != nil {
				return cfg, err
			}
			cfg.MaxConnections = v
		case "min_connections":
			v, err := parseIntArg(d)
			if err != nil {
				return cfg, err
			}
			cfg.MinConnections = &v
		case "connect_timeout":
			v, err := parseDurationArg(d)
			if err != nil {
				return cfg, err
			}
			cfg.ConnectTimeout = v
		case "busy_timeout":
			v, err := parseDurationArg(d)
			if err != nil {
				return cfg, err
			}
			cfg.BusyTimeout = v
		default:
			return cfg, d.Errf("unrecognized database option %q", d.Val())
		}
	}
	if err := cfg.ApplyDefaults(); err != nil {
		return cfg, d.Errf("invalid database %q: %v", name, err)
	}
	return cfg, nil
}

func parseModelDefinition(d *caddyfile.Dispenser, name string) (model.Model, error) {
	definition := model.Model{Name: name}
	level := d.Nesting()
	for d.NextBlock(level) {
		if d.Val() != "field" {
			return definition, d.Errf("unrecognized model option %q", d.Val())
		}
		field, err := parseModelField(d)
		if err != nil {
			return definition, err
		}
		definition.Fields = append(definition.Fields, field)
	}
	if err := definition.Validate(); err != nil {
		return definition, d.Errf("invalid model %q: %v", name, err)
	}
	return definition, nil
}

func parseModelField(d *caddyfile.Dispenser) (model.Field, error) {
	field := model.Field{}
	if !d.NextArg() {
		return field, d.ArgErr()
	}
	field.Name = d.Val()
	if !d.NextArg() {
		return field, d.ArgErr()
	}
	field.Type = d.Val()
	if d.NextArg() {
		return field, d.ArgErr()
	}
	level := d.Nesting()
	for d.NextBlock(level) {
		switch d.Val() {
		case "required":
			field.Required = true
			if d.NextArg() {
				return field, d.ArgErr()
			}
		case "nullable":
			field.Nullable = true
			if d.NextArg() {
				return field, d.ArgErr()
			}
		case "default":
			value, err := nextJSONValue(d)
			if err != nil {
				return field, err
			}
			field.Default = value
		case "min":
			if !d.NextArg() {
				return field, d.ArgErr()
			}
			field.Min = d.Val()
			if d.NextArg() {
				return field, d.ArgErr()
			}
		case "max":
			if !d.NextArg() {
				return field, d.ArgErr()
			}
			field.Max = d.Val()
			if d.NextArg() {
				return field, d.ArgErr()
			}
		case "min_length":
			v, err := parseIntArg(d)
			if err != nil {
				return field, err
			}
			field.MinLength = v
		case "max_length":
			v, err := parseIntArg(d)
			if err != nil {
				return field, err
			}
			field.MaxLength = v
		case "pattern":
			if !d.NextArg() {
				return field, d.ArgErr()
			}
			field.Pattern = d.Val()
			if d.NextArg() {
				return field, d.ArgErr()
			}
		case "enum":
			count := 0
			for d.NextArg() {
				raw, err := jsonValue(d.Val())
				if err != nil {
					return field, d.Errf("invalid enum value: %v", err)
				}
				field.Enum = append(field.Enum, raw)
				count++
			}
			if count == 0 {
				return field, d.ArgErr()
			}
		default:
			return field, d.Errf("unrecognized field option %q", d.Val())
		}
	}
	return field, nil
}

func parseResourceDefinition(d *caddyfile.Dispenser, name string) (ResourceDefinition, error) {
	resource := ResourceDefinition{Name: name}
	level := d.Nesting()
	for d.NextBlock(level) {
		if d.Val() != "key" {
			return resource, d.Errf("unrecognized resource option %q", d.Val())
		}
		var key ResourceKey
		if !d.NextArg() {
			return resource, d.ArgErr()
		}
		key.Name = d.Val()
		if !d.NextArg() {
			return resource, d.ArgErr()
		}
		key.Type = d.Val()
		if d.NextArg() {
			return resource, d.ArgErr()
		}
		resource.Keys = append(resource.Keys, key)
	}
	return resource, nil
}

func parseCacheStoreDefinition(d *caddyfile.Dispenser) (CacheStoreDefinition, error) {
	var store CacheStoreDefinition
	level := d.Nesting()
	for d.NextBlock(level) {
		switch d.Val() {
		case "max_entries":
			v, err := parseIntArg(d)
			if err != nil {
				return store, err
			}
			store.MaxEntries = v
		case "max_bytes":
			v, err := parseInt64Arg(d)
			if err != nil {
				return store, err
			}
			store.MaxBytes = v
		case "algorithm":
			if !d.NextArg() {
				return store, d.ArgErr()
			}
			store.Algorithm = d.Val()
			if d.NextArg() {
				return store, d.ArgErr()
			}
		default:
			return store, d.Errf("unrecognized cache_store option %q", d.Val())
		}
	}
	return store, nil
}

func nextJSONValue(d *caddyfile.Dispenser) (json.RawMessage, error) {
	if !d.NextArg() {
		return nil, d.ArgErr()
	}
	value, err := jsonValue(d.Val())
	if err != nil {
		return nil, d.Errf("invalid JSON value: %v", err)
	}
	if d.NextArg() {
		return nil, d.ArgErr()
	}
	return value, nil
}

func jsonValue(value string) (json.RawMessage, error) {
	if json.Valid([]byte(value)) {
		return json.RawMessage(value), nil
	}
	encoded, err := json.Marshal(value)
	return json.RawMessage(encoded), err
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
func parseInt64Arg(d *caddyfile.Dispenser) (int64, error) {
	if !d.NextArg() {
		return 0, d.ArgErr()
	}
	v, err := strconv.ParseInt(d.Val(), 10, 64)
	if err != nil {
		return 0, d.Errf("invalid integer: %v", err)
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
