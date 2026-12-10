package config

import (
	"errors"
	"fmt"
	"strings"
)

type RouteTarget struct {
	Hosts    []string
	Paths    []string
	SSE      bool
	Triggers []string
}

func ValidateTargets(routes []RouteTarget) error {
	endpoints := map[string]struct{}{}
	for _, route := range routes {
		if !route.SSE {
			continue
		}
		if len(route.Paths) == 0 {
			return errors.New("SSE endpoint must have a static exact path")
		}
		for _, host := range hostsOrAny(route.Hosts) {
			for _, path := range route.Paths {
				if !staticPath(path) {
					return fmt.Errorf("SSE endpoint path %q must be static and exact", path)
				}
				key := host + "\x00" + strings.ToLower(path)
				if _, exists := endpoints[key]; exists {
					return fmt.Errorf("ambiguous SSE endpoint %q on %q", path, host)
				}
				endpoints[key] = struct{}{}
			}
		}
	}
	for _, route := range routes {
		for _, trigger := range route.Triggers {
			if !staticPath(trigger) {
				return fmt.Errorf("trigger path %q must be static and exact", trigger)
			}
			found := false
			for _, host := range hostsOrAny(route.Hosts) {
				if _, ok := endpoints[host+"\x00"+strings.ToLower(trigger)]; ok {
					found = true
					break
				}
			}
			if !found {
				if _, ok := endpoints["*\x00"+strings.ToLower(trigger)]; ok {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("trigger path %q does not resolve to an SSE endpoint in the same site", trigger)
			}
		}
	}
	return nil
}
func hostsOrAny(hosts []string) []string {
	if len(hosts) == 0 {
		return []string{"*"}
	}
	result := make([]string, 0, len(hosts))
	for _, h := range hosts {
		result = append(result, strings.ToLower(h))
	}
	return result
}
func staticPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "*{}")
}

func StaticPath(path string) bool { return staticPath(path) }
