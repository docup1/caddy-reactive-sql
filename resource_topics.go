package reactivesql

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
)

var processResourceTopics = registry.NewResourceTopics()

func (a *App) resourceFingerprint(resource string, keys map[string]any) (string, error) {
	definition, ok := a.Resources[resource]
	if !ok {
		return "", errors.New("unknown SQL resource")
	}
	typed := make([]struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Value any    `json:"value"`
	}, 0, len(definition.Keys))
	for _, key := range definition.Keys {
		value, ok := keys[key.Name]
		if !ok {
			return "", errors.New("resource key is missing")
		}
		value, err := (model.Field{Type: key.Type}).Convert(value)
		if err != nil {
			return "", errors.New("resource key is invalid")
		}
		typed = append(typed, struct {
			Name  string `json:"name"`
			Type  string `json:"type"`
			Value any    `json:"value"`
		}{Name: key.Name, Type: key.Type, Value: value})
	}
	data, err := json.Marshal(typed)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (a *App) registerResourceSubscription(resource, database string, r *http.Request, keys map[string]any) (string, func(), error) {
	fingerprint, err := a.resourceFingerprint(resource, keys)
	if err != nil {
		return "", nil, err
	}
	site := normalizeResourceSite(r.Host)
	identity := resource + "\x00" + database + "\x00" + site + "\x00" + r.URL.Path + "\x00" + fingerprint
	pathSum := sha256.Sum256([]byte(identity))
	path := "/__reactive_sql/resource/" + hex.EncodeToString(pathSum[:])
	key := registry.ResourceTopicKey{Resource: resource, Database: database, Site: site, Key: fingerprint}
	return path, processResourceTopics.Register(key, path), nil
}

func (a *App) applyInvalidations(r *http.Request, database string, invalidations []resourceInvalidation) {
	if a == nil || r == nil {
		return
	}
	site := normalizeResourceSite(r.Host)
	seen := make(map[string]bool, len(invalidations))
	for _, invalidation := range invalidations {
		key := registry.ResourceTopicKey{Resource: invalidation.Resource, Database: database, Site: site}
		all := invalidation.All
		fingerprint := ""
		if !all {
			resolved, err := a.resourceFingerprint(invalidation.Resource, invalidation.Keys)
			if err != nil {
				all = true
			} else {
				fingerprint = resolved
			}
		}
		identity := invalidation.Resource + "\x00" + fingerprint
		if all {
			identity = invalidation.Resource + "\x00all"
		}
		if seen[identity] {
			continue
		}
		seen[identity] = true
		key.Key = fingerprint
		if all {
			invalidateResourceCaches(invalidation.Resource, database, site, "", true)
		} else {
			invalidateResourceCaches(invalidation.Resource, database, site, fingerprint, false)
		}
		if a.metrics != nil {
			a.metrics.RecordCacheInvalidation()
		}
		for _, path := range processResourceTopics.Paths(key, all) {
			processGenerations.Trigger(r.Host, path)
		}
	}
}

func normalizeResourceSite(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	return strings.TrimSuffix(host, ".")
}
