package registry

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedSubscribersCoalesceRefreshes(t *testing.T) {
	s := New(Options{Workers: 2})
	defer s.Stop()
	var calls atomic.Int32
	refresh := func(context.Context) ([]byte, error) { calls.Add(1); return []byte(`[{"v":1}]`), nil }
	var subs []*Subscription
	for i := 0; i < 100; i++ {
		sub, snapshot, err := s.Subscribe(context.Background(), "app.example.com", "/events", "shared", []any{"tenant-a"}, refresh, EndpointLimits{})
		if err != nil {
			t.Fatal(err)
		}
		if string(snapshot) != `[{"v":1}]` {
			t.Fatalf("unexpected snapshot %s", snapshot)
		}
		subs = append(subs, sub)
	}
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
	}()
	if got := calls.Load(); got != 1 {
		t.Fatalf("initial query count=%d, want 1", got)
	}
	s.Trigger("app.example.com", "/events")
	waitFor(t, func() bool { return calls.Load() == 2 })
	if got := s.GroupCount("app.example.com", "/events"); got != 1 {
		t.Fatalf("groups=%d want 1", got)
	}
}

func TestPrivateGroupsRefreshIndependently(t *testing.T) {
	s := New(Options{Workers: 2})
	defer s.Stop()
	refreshA := func(_ context.Context) ([]byte, error) { return []byte(`[1]`), nil }
	refreshB := func(_ context.Context) ([]byte, error) { return []byte(`[2]`), nil }
	a, _, err := s.Subscribe(context.Background(), "a", "/events", "private", []any{1}, refreshA, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, _, err := s.Subscribe(context.Background(), "a", "/events", "private", []any{2}, refreshB, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if s.GroupCount("a", "/events") != 2 {
		t.Fatal("private subscribers shared a group")
	}
	s.Trigger("a", "/events")
	if event := receiveEvent(t, a.Events()); string(event.Data) != `[1]` {
		t.Fatalf("first private snapshot=%s", event.Data)
	}
	if event := receiveEvent(t, b.Events()); string(event.Data) != `[2]` {
		t.Fatalf("second private snapshot=%s", event.Data)
	}
}

func TestSubscribeDuringRefreshWaitsForPostTriggerSnapshot(t *testing.T) {
	s := New(Options{Workers: 1})
	defer s.Stop()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	refresh := func(ctx context.Context) ([]byte, error) {
		n := calls.Add(1)
		if n == 1 {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []byte(fmt.Sprintf("[%d]", n)), nil
	}
	result := make(chan struct {
		snapshot []byte
		err      error
	}, 1)
	go func() {
		_, snapshot, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, refresh, EndpointLimits{})
		result <- struct {
			snapshot []byte
			err      error
		}{snapshot, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial refresh did not start")
	}
	s.Trigger("a", "/events")
	close(release)
	select {
	case got := <-result:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if string(got.snapshot) != `[2]` {
			t.Fatalf("initial snapshot=%s want latest [2]", got.snapshot)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription did not receive a snapshot after the concurrent trigger")
	}
}

func TestTriggerDuringRefreshSchedulesLatestSnapshot(t *testing.T) {
	s := New(Options{Workers: 1})
	defer s.Stop()
	var calls atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	refresh := func(context.Context) ([]byte, error) {
		n := calls.Add(1)
		started <- struct{}{}
		if n == 2 {
			<-release
		}
		return []byte(fmt.Sprintf(`[ %d ]`, n)), nil
	}
	sub, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, refresh, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	<-started // drain the initial snapshot query
	s.Trigger("a", "/events")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}
	s.Trigger("a", "/events")
	close(release)
	waitFor(t, func() bool { return calls.Load() >= 3 })
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond * 5)
	}
	t.Fatal("condition not reached before timeout")
}

func receiveEvent(t *testing.T, events <-chan Event) Event {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("subscription closed before event")
		}
		return event
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func TestNoSubscribersMeansNoRefreshAfterTrigger(t *testing.T) {
	s := New(Options{})
	defer s.Stop()
	var calls atomic.Int32
	sub, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, func(context.Context) ([]byte, error) { calls.Add(1); return []byte(`[]`), nil }, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	s.Trigger("a", "/events")
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("refresh ran with no subscribers: %d calls", got)
	}
	if got := s.GroupCount("a", "/events"); got != 0 {
		t.Fatalf("empty groups retained: %d", got)
	}
}

func TestDistinctSuppressesUnchangedSnapshot(t *testing.T) {
	s := New(Options{})
	defer s.Stop()
	var calls atomic.Int32
	sub, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, func(context.Context) ([]byte, error) { calls.Add(1); return []byte(`[]`), nil }, EndpointLimits{Distinct: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	s.Trigger("a", "/events")
	waitFor(t, func() bool { return calls.Load() == 2 })
	select {
	case event := <-sub.Events():
		t.Fatalf("unchanged snapshot was sent: %#v", event)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestSlowSubscriberKeepsOnlyNewestPendingSnapshot(t *testing.T) {
	s := New(Options{})
	defer s.Stop()
	var calls atomic.Int32
	sub, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, func(context.Context) ([]byte, error) { return []byte(fmt.Sprintf("[%d]", calls.Add(1))), nil }, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for want := int32(2); want <= 4; want++ {
		s.Trigger("a", "/events")
		waitFor(t, func() bool { return calls.Load() >= want })
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case event := <-sub.Events():
		if string(event.Data) != "[4]" {
			t.Fatalf("pending event=%s, want latest [4]", event.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("latest snapshot not queued")
	}
	if len(sub.Events()) > 1 {
		t.Fatal("subscriber queue exceeded one pending event")
	}
}

func TestRefreshErrorRetriesAndPublishesRecovery(t *testing.T) {
	s := New(Options{})
	defer s.Stop()
	var calls atomic.Int32
	sub, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, func(context.Context) ([]byte, error) {
		n := calls.Add(1)
		if n == 2 {
			return nil, fmt.Errorf("database unavailable")
		}
		return []byte(fmt.Sprintf("[%d]", n)), nil
	}, EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	s.Trigger("a", "/events")
	select {
	case event := <-sub.Events():
		if event.Kind != "error" {
			t.Fatalf("event kind=%q want error", event.Kind)
		}
	case <-time.After(time.Second):
		t.Fatal("refresh error was not published")
	}
	select {
	case event := <-sub.Events():
		if event.Kind != "snapshot" || string(event.Data) != "[3]" {
			t.Fatalf("recovery event=%#v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not recover")
	}
}

func TestEndpointLimitsApplyAcrossGroups(t *testing.T) {
	s := New(Options{})
	defer s.Stop()
	refresh := func(context.Context) ([]byte, error) { return []byte(`[]`), nil }
	limits := EndpointLimits{MaxSubscribers: 2, MaxGroups: 2}
	a, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", []any{1}, refresh, limits)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", []any{2}, refresh, limits)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, _, err = s.Subscribe(context.Background(), "a", "/events", "shared", []any{3}, refresh, limits); err != ErrLimit {
		t.Fatalf("third subscriber error=%v want limit", err)
	}
}

func TestEndpointLimitsSpanResourceSpecificPaths(t *testing.T) {
	s := New(Options{Workers: 2})
	defer s.Stop()
	refresh := func(context.Context) ([]byte, error) { return []byte(`[]`), nil }
	limits := EndpointLimits{MaxSubscribers: 1, MaxGroups: 10, EndpointKey: "sql-sse-handler-1"}
	sub, _, err := s.Subscribe(context.Background(), "a", "/resource/id-1", "shared", []any{"id-1"}, refresh, limits)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	_, _, err = s.Subscribe(context.Background(), "a", "/resource/id-2", "shared", []any{"id-2"}, refresh, limits)
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("second resource group error=%v, want ErrLimit", err)
	}
}

func TestStopCancelsRefreshAndWaitsForWorkers(t *testing.T) {
	s := New(Options{Workers: 1})
	result := make(chan error, 1)
	go func() {
		_, _, err := s.Subscribe(context.Background(), "a", "/events", "shared", nil, func(ctx context.Context) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }, EndpointLimits{})
		result <- err
	}()
	waitFor(t, func() bool { groups, _ := s.Counts(); return groups == 1 })
	s.Stop()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("stopped subscription succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription did not stop")
	}
}
