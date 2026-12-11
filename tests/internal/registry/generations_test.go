package registry

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestGenerationSetBroadcastsLateCommitsToCurrentAndOverlappingConfigs(t *testing.T) {
	set := NewGenerationSet()
	old, newer := New(Options{}), New(Options{})
	defer old.Stop()
	defer newer.Stop()
	set.Register(old)
	set.Register(newer)
	defer set.Unregister(old)
	defer set.Unregister(newer)
	var oldCalls, newCalls atomic.Int32
	refresh := func(counter *atomic.Int32) RefreshFunc {
		return func(context.Context) ([]byte, error) { counter.Add(1); return []byte(`[]`), nil }
	}
	a, _, err := old.Subscribe(context.Background(), "app.example.com", "/events", "shared", nil, refresh(&oldCalls), EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, _, err := newer.Subscribe(context.Background(), "app.example.com", "/events", "shared", nil, refresh(&newCalls), EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	set.Trigger("app.example.com", "/events")
	waitFor(t, func() bool { return oldCalls.Load() >= 2 && newCalls.Load() >= 2 })
}
