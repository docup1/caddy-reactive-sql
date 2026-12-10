package reactivesql

import (
	"errors"
	"fmt"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/config"
)

func (a *App) validateRoutes() error {
	if a.ctx.Context == nil {
		return nil
	}
	raw, err := a.ctx.AppIfConfigured("http")
	if errors.Is(err, caddy.ErrNotConfigured) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("loading HTTP app for trigger validation: %w", err)
	}
	httpApp, ok := raw.(*caddyhttp.App)
	if !ok {
		return fmt.Errorf("http app has unexpected type %T", raw)
	}
	var targets []config.RouteTarget
	collect := func(routes caddyhttp.RouteList) { walkRoutes(routes, nil, nil, &targets) }
	for _, server := range httpApp.Servers {
		collect(server.Routes)
	}
	if err := config.ValidateTargets(targets); err != nil {
		return fmt.Errorf("validating SQL SSE trigger paths: %w", err)
	}
	return nil
}
func walkRoutes(routes caddyhttp.RouteList, inheritedHosts, inheritedPaths []string, targets *[]config.RouteTarget) {
	for _, route := range routes {
		hosts, paths := matcherTargets(route)
		if len(hosts) == 0 {
			hosts = inheritedHosts
		}
		if len(paths) == 0 {
			paths = inheritedPaths
		}
		for _, handler := range route.Handlers {
			switch h := handler.(type) {
			case *SQLHandler:
				*targets = append(*targets, config.RouteTarget{Hosts: hosts, Paths: paths, Triggers: h.Triggers})
			case *SSEHandler:
				*targets = append(*targets, config.RouteTarget{Hosts: hosts, Paths: paths, SSE: true})
			case *caddyhttp.Subroute:
				walkRoutes(h.Routes, hosts, paths, targets)
			}
		}
	}
}
func matcherTargets(route caddyhttp.Route) (hosts, paths []string) {
	for _, set := range route.MatcherSets {
		for _, matcher := range set {
			switch m := matcher.(type) {
			case caddyhttp.MatchHost:
				hosts = append(hosts, []string(m)...)
			case *caddyhttp.MatchHost:
				if m != nil {
					hosts = append(hosts, []string(*m)...)
				}
			case caddyhttp.MatchPath:
				for _, path := range []string(m) {
					if config.StaticPath(path) {
						paths = append(paths, path)
					}
				}
			case *caddyhttp.MatchPath:
				if m != nil {
					for _, path := range []string(*m) {
						if config.StaticPath(path) {
							paths = append(paths, path)
						}
					}
				}
			}
		}
	}
	return unique(hosts), unique(paths)
}
