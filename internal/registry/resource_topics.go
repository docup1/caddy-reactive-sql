package registry

import (
	"sort"
	"sync"
)

type ResourceTopicKey struct {
	Resource string
	Database string
	Site     string
	Key      string
}

type ResourceTopics struct {
	mu     sync.RWMutex
	groups map[ResourceTopicKey]map[string]int
}

func NewResourceTopics() *ResourceTopics {
	return &ResourceTopics{groups: make(map[ResourceTopicKey]map[string]int)}
}

func (topics *ResourceTopics) Register(key ResourceTopicKey, path string) func() {
	topics.mu.Lock()
	paths := topics.groups[key]
	if paths == nil {
		paths = make(map[string]int)
		topics.groups[key] = paths
	}
	paths[path]++
	topics.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			topics.mu.Lock()
			defer topics.mu.Unlock()
			paths := topics.groups[key]
			if paths == nil {
				return
			}
			if paths[path] > 1 {
				paths[path]--
			} else {
				delete(paths, path)
			}
			if len(paths) == 0 {
				delete(topics.groups, key)
			}
		})
	}
}

func (topics *ResourceTopics) Paths(key ResourceTopicKey, all bool) []string {
	topics.mu.RLock()
	defer topics.mu.RUnlock()
	paths := make(map[string]struct{})
	if !all {
		for path := range topics.groups[key] {
			paths[path] = struct{}{}
		}
	} else {
		for candidate, groupPaths := range topics.groups {
			if candidate.Resource != key.Resource || candidate.Database != key.Database || candidate.Site != key.Site {
				continue
			}
			for path := range groupPaths {
				paths[path] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// ResourceDestination identifies a registered SSE endpoint across sites.
type ResourceDestination struct {
	Site string
	Path string
}

// Destinations returns matching endpoints across every site for this resource
// and database. Each endpoint still retains its own subscription scope.
func (topics *ResourceTopics) Destinations(key ResourceTopicKey, all bool) []ResourceDestination {
	topics.mu.RLock()
	defer topics.mu.RUnlock()
	destinations := make([]ResourceDestination, 0)
	for candidate, paths := range topics.groups {
		if candidate.Resource != key.Resource || candidate.Database != key.Database || (!all && candidate.Key != key.Key) {
			continue
		}
		for path := range paths {
			destinations = append(destinations, ResourceDestination{Site: candidate.Site, Path: path})
		}
	}
	return destinations
}
