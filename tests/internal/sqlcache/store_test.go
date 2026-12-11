package sqlcache

import (
	"net/http"
	"testing"
	"time"
)

func TestStoreCopiesValuesAndInvalidatesResourceTags(t *testing.T) {
	store := New(2, 1024)
	tags := []string{"resource/project/site-a/id-1", "resource/project/site-a"}
	snapshot := store.Snapshot(tags)
	value := Value{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"id":1}`)}
	if !store.Put("key", value, time.Minute, tags, snapshot) {
		t.Fatal("fresh value was not cached")
	}
	value.Body[0] = 'x'
	got, ok := store.Get("key")
	if !ok || string(got.Body) != `{"id":1}` {
		t.Fatalf("cached response=%q ok=%t", got.Body, ok)
	}
	store.Invalidate("resource/project/site-a/id-1")
	if _, ok := store.Get("key"); ok {
		t.Fatal("resource entry survived invalidation")
	}
}

func TestStoreRejectsWriteAfterConcurrentInvalidation(t *testing.T) {
	store := New(2, 1024)
	tags := []string{"resource/project/site-a/id-1"}
	snapshot := store.Snapshot(tags)
	store.Invalidate(tags[0])
	if store.Put("stale", Value{Status: 200, Body: []byte("old")}, time.Minute, tags, snapshot) {
		t.Fatal("stale response was cached")
	}
}

func TestStoreExpiresAndEvictsLeastRecentlyUsed(t *testing.T) {
	store := New(2, 1024)
	if !store.Put("one", Value{Status: 200, Body: []byte("1")}, time.Minute, nil, nil) {
		t.Fatal("put one")
	}
	if !store.Put("two", Value{Status: 200, Body: []byte("2")}, time.Minute, nil, nil) {
		t.Fatal("put two")
	}
	if _, ok := store.Get("one"); !ok {
		t.Fatal("expected entry one")
	}
	if stored, evicted := store.PutWithEvictions("three", Value{Status: 200, Body: []byte("3")}, time.Minute, nil, nil); !stored || evicted != 1 {
		t.Fatalf("put three stored=%t evicted=%d, want true and one LRU eviction", stored, evicted)
	}
	if _, ok := store.Get("two"); ok {
		t.Fatal("least recently used entry was not evicted")
	}
	if !store.Put("short", Value{Status: 200, Body: []byte("x")}, time.Millisecond, nil, nil) {
		t.Fatal("put short")
	}
	time.Sleep(5 * time.Millisecond)
	if _, ok := store.Get("short"); ok {
		t.Fatal("expired entry was returned")
	}
}
