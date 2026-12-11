package sqlcache

import (
	"container/list"
	"net/http"
	"sync"
	"time"
)

type Value struct {
	Status int
	Header http.Header
	Body   []byte
}

type entry struct {
	key      string
	value    Value
	expires  time.Time
	tags     []string
	bytes    int64
	listItem *list.Element
}

// Store is a bounded process-local LRU with TTL and resource generation guards.
type Store struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	usedBytes  int64
	items      map[string]*entry
	tags       map[string]map[string]struct{}
	versions   map[string]uint64
	lru        *list.List
}

func New(maxEntries int, maxBytes int64) *Store {
	if maxEntries <= 0 {
		maxEntries = 1000
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	return &Store{maxEntries: maxEntries, maxBytes: maxBytes, items: make(map[string]*entry), tags: make(map[string]map[string]struct{}), versions: make(map[string]uint64), lru: list.New()}
}

func (s *Store) Get(key string) (Value, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[key]
	if item == nil {
		return Value{}, false
	}
	if !time.Now().Before(item.expires) {
		s.removeLocked(item)
		return Value{}, false
	}
	s.lru.MoveToFront(item.listItem)
	return cloneValue(item.value), true
}

func (s *Store) Snapshot(tags []string) map[string]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]uint64, len(tags))
	for _, tag := range tags {
		result[tag] = s.versions[tag]
	}
	return result
}

func (s *Store) Put(key string, value Value, ttl time.Duration, tags []string, snapshot map[string]uint64) bool {
	stored, _ := s.PutWithEvictions(key, value, ttl, tags, snapshot)
	return stored
}

func (s *Store) PutWithEvictions(key string, value Value, ttl time.Duration, tags []string, snapshot map[string]uint64) (bool, int) {
	if ttl <= 0 || key == "" {
		return false, 0
	}
	copyValue := cloneValue(value)
	entryBytes := int64(len(copyValue.Body))
	for name, values := range copyValue.Header {
		entryBytes += int64(len(name))
		for _, v := range values {
			entryBytes += int64(len(v))
		}
	}
	if entryBytes > s.maxBytes {
		return false, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tag := range tags {
		if snapshot[tag] != s.versions[tag] {
			return false, 0
		}
	}
	if old := s.items[key]; old != nil {
		s.removeLocked(old)
	}
	evicted := 0
	for len(s.items) >= s.maxEntries || s.usedBytes+entryBytes > s.maxBytes {
		oldest := s.lru.Back()
		if oldest == nil {
			return false, evicted
		}
		s.removeLocked(oldest.Value.(*entry))
		evicted++
	}
	item := &entry{key: key, value: copyValue, expires: time.Now().Add(ttl), tags: unique(tags), bytes: entryBytes}
	item.listItem = s.lru.PushFront(item)
	s.items[key] = item
	s.usedBytes += entryBytes
	for _, tag := range item.tags {
		if s.tags[tag] == nil {
			s.tags[tag] = make(map[string]struct{})
		}
		s.tags[tag][key] = struct{}{}
	}
	return true, evicted
}

func (s *Store) Invalidate(tag string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions[tag]++
	keys := s.tags[tag]
	count := 0
	for key := range keys {
		if item := s.items[key]; item != nil {
			s.removeLocked(item)
			count++
		}
	}
	return count
}

func (s *Store) Stats() (entries int, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items), s.usedBytes
}

func (s *Store) removeLocked(item *entry) {
	if s.items[item.key] != item {
		return
	}
	delete(s.items, item.key)
	s.lru.Remove(item.listItem)
	s.usedBytes -= item.bytes
	for _, tag := range item.tags {
		delete(s.tags[tag], item.key)
		if len(s.tags[tag]) == 0 {
			delete(s.tags, tag)
		}
	}
}

func cloneValue(value Value) Value {
	copyValue := Value{Status: value.Status, Body: append([]byte(nil), value.Body...), Header: make(http.Header, len(value.Header))}
	for key, values := range value.Header {
		copyValue.Header[key] = append([]string(nil), values...)
	}
	return copyValue
}

func unique(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
