package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/params"
	"github.com/docup1/caddy-reactive-sql/internal/sqlcache"
)

const maxCachedResponseBytes = 4 << 20

type SQLCacheHandler struct {
	Store        string              `json:"store"`
	Database     string              `json:"database,omitempty"`
	TTL          caddy.Duration      `json:"ttl"`
	Keys         []string            `json:"key,omitempty"`
	AccessKey    string              `json:"access_key,omitempty"`
	Public       bool                `json:"public,omitempty"`
	Resource     string              `json:"resource,omitempty"`
	ResourceKeys []params.Binding    `json:"resource_keys,omitempty"`
	ETag         string              `json:"etag,omitempty"`
	Route        *caddyhttp.Subroute `json:"route"`
	app          runtime.Application
	database     string
	routeHandler caddyhttp.Handler
}

func (SQLCacheHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_cache", New: func() caddy.Module { return new(SQLCacheHandler) }}
}

func (h *SQLCacheHandler) Validate() error {
	if !runtime.ValidName(h.Store) {
		return errors.New("sql_cache requires a valid store name")
	}
	if h.Database != "" && !runtime.ValidName(h.Database) {
		return errors.New("sql_cache has an invalid database name")
	}
	if h.TTL <= 0 {
		return errors.New("sql_cache TTL must be positive")
	}
	if h.AccessKey != "" && h.Public {
		return errors.New("sql_cache access_key and public are mutually exclusive")
	}
	if h.AccessKey == "" && !h.Public {
		return errors.New("sql_cache requires access_key or explicit public true")
	}
	if h.AccessKey != "" {
		if err := params.ValidateSource(h.AccessKey); err != nil {
			return fmt.Errorf("sql_cache access_key: %w", err)
		}
	}
	if h.ETag != "" && h.ETag != "strong" {
		return errors.New("sql_cache etag supports only strong")
	}
	for _, key := range h.Keys {
		if err := params.ValidateSource(key); err != nil {
			return err
		}
	}
	if h.Resource != "" {
		if !runtime.ValidName(h.Resource) {
			return errors.New("sql_cache has an invalid resource name")
		}
		seen := map[string]bool{}
		for _, key := range h.ResourceKeys {
			if !validFieldName(key.Field) || seen[key.Field] {
				return fmt.Errorf("sql_cache has invalid or duplicate resource key %q", key.Field)
			}
			if err := params.ValidateSource(key.Source); err != nil {
				return err
			}
			seen[key.Field] = true
		}
	} else if len(h.ResourceKeys) != 0 {
		return errors.New("sql_cache resource keys require resource")
	}
	if h.Route == nil || len(h.Route.Routes) != 1 {
		return errors.New("sql_cache requires exactly one nested route")
	}
	if h.Route.Errors != nil {
		return errors.New("sql_cache route cannot define a private error route")
	}
	return nil
}

func (h *SQLCacheHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	app, err := configuredApp(ctx)
	if err != nil {
		return err
	}
	if app.CacheStore(h.Store) == nil {
		return fmt.Errorf("sql_cache references unknown cache store %q", h.Store)
	}
	if h.Database != "" {
		if _, ok := app.DatabaseConfig(h.Database); !ok {
			return fmt.Errorf("sql_cache references unknown database %q", h.Database)
		}
		h.database = h.Database
	}
	if h.Resource != "" {
		resource, ok := app.Resource(h.Resource)
		if !ok {
			return fmt.Errorf("sql_cache references unknown resource %q", h.Resource)
		}
		if len(resource.Keys) != len(h.ResourceKeys) {
			return fmt.Errorf("sql_cache resource %q requires all resource keys", h.Resource)
		}
		for _, key := range h.ResourceKeys {
			if _, ok := resourceKey(resource, key.Field); !ok {
				return fmt.Errorf("resource %q has no key %q", h.Resource, key.Field)
			}
		}
	}
	if err := h.Route.Provision(ctx); err != nil {
		return fmt.Errorf("provisioning sql_cache route: %w", err)
	}
	h.routeHandler = h.Route.Routes.Compile(terminalHandler)
	if err := validateCacheRoute(h.Route.Routes); err != nil {
		return err
	}
	databaseName, err := routeDatabase(h.Route.Routes)
	if err != nil {
		return err
	}
	if h.database == "" {
		h.database = databaseName
	}
	if h.database != "" && databaseName != "" && h.database != databaseName {
		return errors.New("sql_cache database does not match nested sql_query")
	}
	if h.Resource != "" && h.database == "" {
		return errors.New("sql_cache resource invalidation requires a database")
	}
	h.app = app
	return nil
}

func validateCacheRoute(routes caddyhttp.RouteList) error {
	for _, route := range routes {
		for _, handler := range route.Handlers {
			module := caddy.GetModuleName(handler)
			switch module {
			case "http.handlers.sql_sse":
				return errors.New("sql_sse cannot be cached")
			case "http.handlers.sql_transaction":
				return errors.New("sql_transaction cannot be nested in sql_cache")
			case "http.handlers.sql_cache":
				return errors.New("nested sql_cache is not supported")
			}
			if subroute, ok := handler.(*caddyhttp.Subroute); ok {
				if err := validateCacheRoute(subroute.Routes); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func routeDatabase(routes caddyhttp.RouteList) (string, error) {
	databaseName := ""
	for _, route := range routes {
		for _, handler := range route.Handlers {
			switch h := handler.(type) {
			case *SQLQueryHandler:
				if h.Database == "" {
					continue
				}
				if databaseName != "" && databaseName != h.Database {
					return "", errors.New("sql_cache cannot contain queries from multiple databases")
				}
				databaseName = h.Database
			case *caddyhttp.Subroute:
				nested, err := routeDatabase(h.Routes)
				if err != nil {
					return "", err
				}
				if nested != "" && databaseName != "" && databaseName != nested {
					return "", errors.New("sql_cache cannot contain queries from multiple databases")
				}
				if nested != "" {
					databaseName = nested
				}
			}
		}
	}
	return databaseName, nil
}

func (h *SQLCacheHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return h.runRoute(w, r, next)
	}
	if r.Body != nil && r.Body != http.NoBody {
		return h.runRoute(w, r, next)
	}
	if h.app == nil || h.app.CacheStore(h.Store) == nil {
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("cache_unavailable"))
	}
	if h.Public && (r.Header.Get("Authorization") != "" || len(r.Cookies()) > 0) {
		return h.runRoute(w, r, next)
	}
	requestCacheControl := strings.ToLower(r.Header.Get("Cache-Control"))
	if strings.Contains(requestCacheControl, "no-cache") || strings.Contains(requestCacheControl, "no-store") {
		return h.runRoute(w, r, next)
	}
	identity := make(map[string]any)
	if len(h.Keys) > 0 {
		values := make([]any, 0, len(h.Keys))
		for _, source := range h.Keys {
			value, found, err := state.sources.ResolveValue(r, source, requestPlaceholder(r))
			if err != nil || !found {
				setSQLError(r, state, "invalid_cache_key")
				return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_cache_key"))
			}
			values = append(values, value)
		}
		identity["keys"] = values
	}
	if h.AccessKey != "" {
		access, found, err := state.sources.ResolveValue(r, h.AccessKey, requestPlaceholder(r))
		if err != nil || !found || access == nil || fmt.Sprint(access) == "" {
			setSQLError(r, state, "cache_access_key_missing")
			return caddyhttp.Error(http.StatusBadRequest, errors.New("cache_access_key_missing"))
		}
		identity["access"] = access
	}
	identity["site"] = runtime.NormalizeResourceSite(r.Host)
	identity["path"] = r.URL.Path
	identity["query"] = r.URL.RawQuery
	identity["headers"] = cacheVaryHeaders(r.Header)
	identity["database"] = h.database
	identity["endpoint"] = fmt.Sprintf("%p", h)
	encoded, err := json.Marshal(identity)
	if err != nil {
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("cache_key_error"))
	}
	sum := sha256.Sum256(encoded)
	cacheKey := hex.EncodeToString(sum[:])
	var resourceTags []string
	if h.Resource != "" {
		keys := make(map[string]any, len(h.ResourceKeys))
		resource, _ := h.app.Resource(h.Resource)
		for _, binding := range h.ResourceKeys {
			value, found, resolveErr := state.sources.ResolveValue(r, binding.Source, requestPlaceholder(r))
			definition, ok := resourceKey(resource, binding.Field)
			if resolveErr != nil || !found || !ok {
				setSQLError(r, state, "invalid_resource_key")
				return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
			}
			value, resolveErr = (model.Field{Type: definition.Type}).Convert(value)
			if resolveErr != nil {
				setSQLError(r, state, "invalid_resource_key")
				return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
			}
			keys[binding.Field] = value
		}
		fingerprint, fingerprintErr := h.app.ResourceFingerprint(h.Resource, keys)
		if fingerprintErr != nil {
			setSQLError(r, state, "invalid_resource_key")
			return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
		}
		resourceTags = resourceCacheTags(h.Resource, h.database, runtime.NormalizeResourceSite(r.Host), fingerprint)
	}
	store := h.app.CacheStore(h.Store)
	snapshot := store.Snapshot(resourceTags)
	cached, cacheHit := store.Get(cacheKey)
	if metrics := h.app.Metrics(); metrics != nil {
		if cacheHit {
			metrics.RecordCacheHit()
		} else {
			metrics.RecordCacheMiss()
		}
	}
	if cacheHit {
		if h.ETag == "strong" {
			cached.Header.Set("ETag", strongETag(cached.Body))
		}
		if h.ETag == "strong" && etagMatches(r.Header.Get("If-None-Match"), cached.Header.Get("ETag")) {
			copyHeaders(w.Header(), cached.Header)
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		copyHeaders(w.Header(), cached.Header)
		w.WriteHeader(cached.Status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(cached.Body)
		}
		return nil
	}
	capture := newCacheCapture(w, maxCachedResponseBytes)
	if err := h.runRoute(capture, r, terminalHandler); err != nil {
		return err
	}
	if !capture.overflow && capture.status == http.StatusOK && capture.header.Get("Set-Cookie") == "" && !strings.Contains(strings.ToLower(capture.header.Get("Cache-Control")), "no-store") {
		if h.ETag == "strong" {
			capture.header.Set("ETag", strongETag(capture.body))
		}
		_, evicted := store.PutWithEvictions(cacheKey, sqlcache.Value{Status: capture.status, Header: capture.header, Body: capture.body}, time.Duration(h.TTL), resourceTags, snapshot)
		if metrics := h.app.Metrics(); metrics != nil {
			metrics.RecordCacheEvictions(evicted)
		}
	}
	if h.ETag == "strong" && capture.status == http.StatusOK {
		etag := strongETag(capture.body)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			copyHeaders(w.Header(), capture.header)
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
	}
	capture.FlushTo(r.Method == http.MethodHead)
	return nil
}

func (h *SQLCacheHandler) runRoute(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	state.mu.Lock()
	previousDatabase := state.cacheDatabase
	state.cacheDatabase = h.database
	state.mu.Unlock()
	defer func() {
		state.mu.Lock()
		state.cacheDatabase = previousDatabase
		state.mu.Unlock()
	}()
	if h.routeHandler != nil {
		return h.routeHandler.ServeHTTP(w, r)
	}
	if h.Route != nil {
		return h.Route.ServeHTTP(w, r, terminalHandler)
	}
	if next != nil {
		return next.ServeHTTP(w, r)
	}
	return nil
}

type cacheCapture struct {
	dst       http.ResponseWriter
	header    http.Header
	status    int
	body      []byte
	limit     int
	overflow  bool
	committed bool
}

func newCacheCapture(dst http.ResponseWriter, limit int) *cacheCapture {
	return &cacheCapture{dst: dst, header: make(http.Header), limit: limit}
}
func (w *cacheCapture) Header() http.Header { return w.header }
func (w *cacheCapture) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *cacheCapture) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.overflow {
		w.commit()
		return w.dst.Write(data)
	}
	if len(w.body)+len(data) > w.limit {
		w.overflow = true
		w.commit()
		return w.dst.Write(data)
	}
	w.body = append(w.body, data...)
	return len(data), nil
}
func (w *cacheCapture) Flush() {
	w.overflow = true
	w.commit()
	if flusher, ok := w.dst.(http.Flusher); ok {
		flusher.Flush()
	}
}
func (w *cacheCapture) commit() {
	if w.committed {
		return
	}
	w.committed = true
	copyHeaders(w.dst.Header(), w.header)
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	w.dst.WriteHeader(status)
	if len(w.body) > 0 {
		_, _ = w.dst.Write(w.body)
		w.body = nil
	}
}
func (w *cacheCapture) FlushTo(head bool) {
	copyHeaders(w.dst.Header(), w.header)
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	w.dst.WriteHeader(status)
	if !head && !w.overflow {
		_, _ = w.dst.Write(w.body)
	}
}

func strongETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}
func etagMatches(header, etag string) bool {
	etag = weakComparableETag(etag)
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || weakComparableETag(candidate) == etag {
			return true
		}
	}
	return false
}

func weakComparableETag(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "W/")
}

func cacheVaryHeaders(header http.Header) http.Header {
	result := make(http.Header, len(header))
	for key, values := range header {
		if strings.EqualFold(key, "If-None-Match") {
			continue
		}
		result[key] = append([]string(nil), values...)
	}
	return result
}

func resourceCacheTags(resource, database, site, fingerprint string) []string {
	group := "resource:" + resource + "\x00" + database + "\x00" + site
	global := "resource-all-sites:" + resource + "\x00" + database
	return []string{group + "\x00" + fingerprint, group, global + "\x00" + fingerprint, global}
}

func resourceKey(resource runtime.ResourceDefinition, name string) (runtime.ResourceKey, bool) {
	for _, key := range resource.Keys {
		if key.Name == name {
			return key, true
		}
	}
	return runtime.ResourceKey{}, false
}

var cacheApps = struct {
	sync.RWMutex
	apps map[runtime.Application]struct{}
}{apps: make(map[runtime.Application]struct{})}

func RegisterCacheApp(app runtime.Application) {
	cacheApps.Lock()
	cacheApps.apps[app] = struct{}{}
	cacheApps.Unlock()
}
func UnregisterCacheApp(app runtime.Application) {
	cacheApps.Lock()
	delete(cacheApps.apps, app)
	cacheApps.Unlock()
}
func InvalidateResourceCaches(resource, database, site, fingerprint string, all bool) {
	tags := resourceCacheTags(resource, database, site, fingerprint)
	if all {
		tags = tags[1:2]
	} else {
		tags = tags[:1]
	}
	invalidateCacheTags(tags)
}

func InvalidateResourceCachesAllSites(resource, database, fingerprint string, all bool) {
	global := "resource-all-sites:" + resource + "\x00" + database
	tag := global
	if !all {
		tag += "\x00" + fingerprint
	}
	invalidateCacheTags([]string{tag})
}

func invalidateCacheTags(tags []string) {
	cacheApps.RLock()
	apps := make([]runtime.Application, 0, len(cacheApps.apps))
	for app := range cacheApps.apps {
		apps = append(apps, app)
	}
	cacheApps.RUnlock()
	for _, app := range apps {
		app.InvalidateCacheTags(tags)
	}
}

var _ caddy.Validator = (*SQLCacheHandler)(nil)
var _ caddy.Provisioner = (*SQLCacheHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLCacheHandler)(nil)
