package handlers

import (
	"errors"
	"fmt"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/database"
)

func ValidateRoutes(ctx caddy.Context, application runtime.Application) error {
	if ctx.Context == nil {
		return nil
	}
	raw, err := ctx.AppIfConfigured("http")
	if errors.Is(err, caddy.ErrNotConfigured) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("loading HTTP app for SQL route validation: %w", err)
	}
	httpApp, ok := raw.(*caddyhttp.App)
	if !ok {
		return fmt.Errorf("http app has unexpected type %T", raw)
	}
	for _, server := range httpApp.Servers {
		if err := validateRouteList(server.Routes, "", "", application); err != nil {
			return err
		}
	}
	return nil
}

// validateRouteList checks only SQL execution context. Caddy retains ownership
// of matcher, path, branch, and handler ordering semantics.
func validateRouteList(routes caddyhttp.RouteList, transactionDB, cacheDB string, application runtime.Application) error {
	for _, route := range routes {
		for _, handler := range route.Handlers {
			switch h := handler.(type) {
			case *SQLQueryHandler:
				databaseName := h.Database
				if transactionDB != "" {
					if databaseName != "" && databaseName != transactionDB {
						return fmt.Errorf("sql_query %q database %q does not match sql_transaction database %q", h.Name, databaseName, transactionDB)
					}
					databaseName = transactionDB
				} else if cacheDB != "" {
					if databaseName != "" && databaseName != cacheDB {
						return fmt.Errorf("sql_query %q database %q does not match sql_cache database %q", h.Name, databaseName, cacheDB)
					}
					databaseName = cacheDB
				}
				if databaseName == "" {
					return fmt.Errorf("sql_query %q requires database outside sql_transaction and sql_cache", h.Name)
				}
				config, exists := application.DatabaseConfig(databaseName)
				if !exists {
					return fmt.Errorf("sql_query %q references unknown database %q", h.Name, databaseName)
				}
				if h.query != "" {
					compiledQuery, err := validateSQLIdentifiers(h.query, h.Identifiers)
					if err != nil {
						return fmt.Errorf("sql_query %q identifier contract: %w", h.Name, err)
					}
					values := make(map[string]any, len(h.Binds))
					for _, bind := range h.Binds {
						values[bind.Name] = nil
					}
					if _, _, err := database.RewriteNamedParameters(compiledQuery, config.Driver, values); err != nil {
						return fmt.Errorf("sql_query %q is incompatible with database %q: %w", h.Name, databaseName, err)
					}
				}
			case *SQLTransactionHandler:
				if transactionDB != "" {
					return errors.New("nested sql_transaction is not supported")
				}
				if cacheDB != "" {
					return errors.New("sql_transaction cannot be nested in sql_cache")
				}
				if _, exists := application.DatabaseConfig(h.Database); !exists {
					return fmt.Errorf("sql_transaction references unknown database %q", h.Database)
				}
				if h.Route != nil {
					if err := validateRouteList(h.Route.Routes, h.Database, "", application); err != nil {
						return err
					}
				}
			case *SQLCacheHandler:
				if transactionDB != "" {
					return errors.New("sql_cache cannot run inside sql_transaction")
				}
				if h.Route != nil {
					if err := validateRouteList(h.Route.Routes, "", h.database, application); err != nil {
						return err
					}
				}
			case *SQLSSEHandler:
				if transactionDB != "" {
					return errors.New("sql_sse cannot run inside sql_transaction")
				}
				if cacheDB != "" {
					return errors.New("sql_sse cannot run inside sql_cache")
				}
				if _, exists := application.DatabaseConfig(h.Database); !exists {
					return fmt.Errorf("sql_sse references unknown database %q", h.Database)
				}
			case *caddyhttp.Subroute:
				if err := validateRouteList(h.Routes, transactionDB, cacheDB, application); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
