package configfile

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	appmodule "github.com/docup1/caddy-reactive-sql/caddy/app"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func init() {
	httpcaddyfile.RegisterGlobalOption("reactive_sql", parseReactiveSQL)
}

func parseReactiveSQL(d *caddyfile.Dispenser, _ any) (any, error) {
	d.Next()
	app := &appmodule.App{Databases: make(map[string]database.Config), Models: make(map[string]model.Model), Resources: make(map[string]runtime.ResourceDefinition), CacheStores: make(map[string]runtime.CacheStoreDefinition), Jobs: make(map[string]runtime.JobDefinition)}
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
		case "job":
			if !d.NextArg() {
				return nil, d.ArgErr()
			}
			name := d.Val()
			if d.NextArg() {
				return nil, d.ArgErr()
			}
			if _, exists := app.Jobs[name]; exists {
				return nil, d.Errf("duplicate job %q", name)
			}
			job, err := parseJobDefinition(d)
			if err != nil {
				return nil, err
			}
			app.Jobs[name] = job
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
	return httpcaddyfile.App{Name: runtime.AppModuleID, Value: caddyconfig.JSON(app, nil)}, nil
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

func parseResourceDefinition(d *caddyfile.Dispenser, name string) (runtime.ResourceDefinition, error) {
	resource := runtime.ResourceDefinition{Name: name}
	level := d.Nesting()
	for d.NextBlock(level) {
		if d.Val() != "key" {
			return resource, d.Errf("unrecognized resource option %q", d.Val())
		}
		var key runtime.ResourceKey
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

func parseCacheStoreDefinition(d *caddyfile.Dispenser) (runtime.CacheStoreDefinition, error) {
	var store runtime.CacheStoreDefinition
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

func parseJobDefinition(d *caddyfile.Dispenser) (runtime.JobDefinition, error) {
	var job runtime.JobDefinition
	seen := make(map[string]bool)
	level := d.Nesting()
	for d.NextBlock(level) {
		option := d.Val()
		if option != "invalidate" && seen[option] {
			return job, d.Errf("duplicate job option %q", option)
		}
		seen[option] = true
		switch option {
		case "database", "query":
			if !d.NextArg() {
				return job, d.ArgErr()
			}
			value := d.Val()
			if d.NextArg() {
				return job, d.ArgErr()
			}
			if option == "database" {
				job.Database = value
			} else {
				job.Query = value
			}
		case "interval", "timeout":
			value, err := parseDurationArg(d)
			if err != nil {
				return job, err
			}
			if option == "interval" {
				job.Interval = caddy.Duration(value)
			} else {
				job.Timeout = caddy.Duration(value)
			}
		case "invalidate":
			if !d.NextArg() {
				return job, d.ArgErr()
			}
			spec := runtime.JobInvalidation{Resource: d.Val(), Keys: make(map[string]string)}
			if d.NextArg() {
				key := d.Val()
				if d.NextArg() {
					return job, d.ArgErr()
				}
				spec.Keys[key] = key
			} else {
				nested := d.Nesting()
				for d.NextBlock(nested) {
					if d.Val() != "key" || !d.NextArg() {
						return job, d.ArgErr()
					}
					key := d.Val()
					if !d.NextArg() {
						return job, d.ArgErr()
					}
					column := d.Val()
					if d.NextArg() {
						return job, d.ArgErr()
					}
					if _, exists := spec.Keys[key]; exists {
						return job, d.Errf("duplicate resource key %q", key)
					}
					spec.Keys[key] = column
				}
			}
			job.Invalidate = append(job.Invalidate, spec)
		default:
			return job, d.Errf("unrecognized job option %q", option)
		}
	}
	return job, nil
}
