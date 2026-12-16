package registry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

var ErrLimit = errors.New("SSE endpoint limit exceeded")
var ErrStopped = errors.New("SSE scheduler stopped")

type RefreshFunc func(context.Context) ([]byte, error)
type Event struct {
	Kind string
	Data []byte
	Code string
	err  error
}
type Options struct {
	Workers  int
	Debounce time.Duration
}
type EndpointLimits struct {
	MaxSubscribers int
	MaxGroups      int
	Distinct       bool
	Debounce       time.Duration
	EndpointKey    string
}
type Subscription struct {
	scheduler *Scheduler
	group     *group
	id        string
	ready     chan Event
	events    chan Event
	closeOnce sync.Once
}

func (s *Subscription) Events() <-chan Event { return s.events }
func (s *Subscription) Close() {
	if s != nil {
		s.closeOnce.Do(func() { s.scheduler.remove(s.group, s.id) })
	}
}

type Scheduler struct {
	ctx               context.Context
	cancel            context.CancelFunc
	mu                sync.Mutex
	groups            map[string]*group
	byEndpoint        map[string]map[string]*group
	byLimitEndpoint   map[string]map[string]*group
	sem               chan struct{}
	wg                sync.WaitGroup
	debounce          time.Duration
	stopped           bool
	refreshes         uint64
	refreshErrors     uint64
	coalescedTriggers uint64
	refreshNanos      int64
}
type group struct {
	key, endpoint, limitEndpoint, host, path string
	scope                                    string
	limits                                   EndpointLimits
	refresh                                  RefreshFunc
	ctx                                      context.Context
	cancel                                   context.CancelFunc
	subs                                     map[string]*subscriber
	revision                                 uint64
	dirty                                    bool
	running                                  bool
	hasSnapshot                              bool
	last                                     []byte
	signal                                   chan struct{}
	backoff                                  time.Duration
	debounce                                 time.Duration
}
type subscriber struct {
	id        string
	ready     chan Event
	events    chan Event
	readySent bool
	requested uint64
}

func New(opts Options) *Scheduler {
	if opts.Workers <= 0 {
		opts.Workers = 8
	}
	if opts.Debounce < 0 {
		opts.Debounce = 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{ctx: ctx, cancel: cancel, groups: make(map[string]*group), byEndpoint: make(map[string]map[string]*group), byLimitEndpoint: make(map[string]map[string]*group), sem: make(chan struct{}, opts.Workers), debounce: opts.Debounce}
}
func (s *Scheduler) Subscribe(ctx context.Context, host, path, scope string, args []any, refresh RefreshFunc, limits EndpointLimits) (*Subscription, []byte, error) {
	if scope != "shared" {
		scope = "private"
	}
	if limits.MaxSubscribers <= 0 {
		limits.MaxSubscribers = 1000
	}
	if limits.MaxGroups <= 0 {
		limits.MaxGroups = 500
	}
	path = normalizePath(path)
	endpoint := normalizeHost(host) + "\x00" + path
	limitEndpoint := endpoint
	if limits.EndpointKey != "" {
		limitEndpoint = normalizeHost(host) + "\x00" + normalizePath(limits.EndpointKey)
	}
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return nil, nil, err
	}
	base := scope + "\x00" + string(argsJSON)
	if scope == "private" {
		base += "\x00" + randomID()
	}
	key := endpoint + "\x00" + base
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, nil, ErrStopped
	}
	ep := s.byLimitEndpoint[limitEndpoint]
	var endpointSubscribers int
	for _, existing := range ep {
		endpointSubscribers += len(existing.subs)
	}
	if endpointSubscribers >= limits.MaxSubscribers {
		s.mu.Unlock()
		return nil, nil, ErrLimit
	}
	g := s.groups[key]
	if g == nil {
		if len(ep) >= limits.MaxGroups {
			s.mu.Unlock()
			return nil, nil, ErrLimit
		}
		gctx, gcancel := context.WithCancel(s.ctx)
		g = &group{key: key, endpoint: endpoint, limitEndpoint: limitEndpoint, host: normalizeHost(host), path: path, scope: scope, limits: limits, refresh: refresh, ctx: gctx, cancel: gcancel, subs: make(map[string]*subscriber), revision: 1, dirty: true, signal: make(chan struct{}, 1), backoff: 250 * time.Millisecond, debounce: limits.Debounce}
		s.groups[key] = g
		if s.byEndpoint[endpoint] == nil {
			s.byEndpoint[endpoint] = make(map[string]*group)
		}
		s.byEndpoint[endpoint][key] = g
		if s.byLimitEndpoint[limitEndpoint] == nil {
			s.byLimitEndpoint[limitEndpoint] = make(map[string]*group)
		}
		s.byLimitEndpoint[limitEndpoint][key] = g
		s.wg.Add(1)
		go s.run(g)
	}
	id := randomID()
	sub := &subscriber{id: id, ready: make(chan Event, 1), events: make(chan Event, 1), requested: g.revision}
	g.subs[id] = sub
	subscription := &Subscription{scheduler: s, group: g, id: id, ready: sub.ready, events: sub.events}
	if g.hasSnapshot && !g.dirty && !g.running {
		sub.readySent = true
		sub.ready <- Event{Kind: "snapshot", Data: append([]byte(nil), g.last...)}
	} else if !g.running {
		select {
		case g.signal <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	select {
	case event := <-sub.ready:
		if event.err != nil {
			subscription.Close()
			return nil, nil, event.err
		}
		return subscription, event.Data, nil
	case <-ctx.Done():
		subscription.Close()
		return nil, nil, ctx.Err()
	case <-s.ctx.Done():
		subscription.Close()
		return nil, nil, ErrStopped
	}
}
func (s *Scheduler) Trigger(host, path string) {
	path = normalizePath(path)
	endpoint := normalizeHost(host) + "\x00" + path
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.byEndpoint[endpoint] {
		if g.dirty || g.running {
			s.coalescedTriggers++
		}
		g.revision++
		g.dirty = true
		select {
		case g.signal <- struct{}{}:
		default:
		}
	}
}
func (s *Scheduler) GroupCount(host, path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byEndpoint[normalizeHost(host)+"\x00"+normalizePath(path)])
}
func (s *Scheduler) Counts() (groups, subscribers int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	groups = len(s.groups)
	for _, g := range s.groups {
		subscribers += len(g.subs)
	}
	return
}
func (s *Scheduler) remove(g *group, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.groups[g.key]; current != g {
		return
	}
	sub := g.subs[id]
	if sub == nil {
		return
	}
	delete(g.subs, id)
	close(sub.events)
	if len(g.subs) == 0 {
		s.deleteGroupLocked(g)
		g.cancel()
	}
}

func (s *Scheduler) deleteGroupLocked(g *group) {
	delete(s.groups, g.key)
	delete(s.byEndpoint[g.endpoint], g.key)
	if len(s.byEndpoint[g.endpoint]) == 0 {
		delete(s.byEndpoint, g.endpoint)
	}
	delete(s.byLimitEndpoint[g.limitEndpoint], g.key)
	if len(s.byLimitEndpoint[g.limitEndpoint]) == 0 {
		delete(s.byLimitEndpoint, g.limitEndpoint)
	}
}
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.cancel()
	for _, g := range s.groups {
		g.cancel()
		for _, sub := range g.subs {
			close(sub.events)
		}
	}
	s.groups = make(map[string]*group)
	s.byEndpoint = make(map[string]map[string]*group)
	s.byLimitEndpoint = make(map[string]map[string]*group)
	s.mu.Unlock()
	s.wg.Wait()
}
func (s *Scheduler) run(g *group) {
	defer s.wg.Done()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-g.signal:
		}
		if g.debounce <= 0 {
			g.debounce = s.debounce
		}
		if g.debounce > time.Second {
			g.debounce = time.Second
		}
		if g.debounce > 0 && !s.waitDebounce(g) {
			return
		}
		select {
		case s.sem <- struct{}{}:
		case <-g.ctx.Done():
			return
		}
		s.mu.Lock()
		if s.groups[g.key] != g || len(g.subs) == 0 {
			s.mu.Unlock()
			<-s.sem
			return
		}
		revision := g.revision
		g.dirty = false
		g.running = true
		refresh := g.refresh
		s.mu.Unlock()
		started := time.Now()
		snapshot, err := refresh(g.ctx)
		elapsed := time.Since(started)
		<-s.sem
		s.mu.Lock()
		s.refreshes++
		s.refreshNanos += int64(elapsed)
		if err != nil {
			s.refreshErrors++
		}
		g.running = false
		if s.groups[g.key] != g {
			s.mu.Unlock()
			return
		}
		if g.revision != revision {
			g.dirty = true
			select {
			case g.signal <- struct{}{}:
			default:
			}
			s.mu.Unlock()
			continue
		}
		if err == nil {
			changed := !g.hasSnapshot || !bytesEqual(g.last, snapshot)
			g.hasSnapshot = true
			g.last = append(g.last[:0], snapshot...)
			g.backoff = 250 * time.Millisecond
			if changed || !g.limits.Distinct {
				for _, sub := range g.subs {
					event := Event{Kind: "snapshot", Data: append([]byte(nil), snapshot...)}
					if !sub.readySent && sub.requested <= revision {
						sub.readySent = true
						select {
						case sub.ready <- event:
						default:
						}
					} else if sub.readySent {
						sendLatest(sub.events, event)
					}
				}
			}
			s.mu.Unlock()
			continue
		}
		code := "refresh_failed"
		var pgerr *pgconn.PgError
		if errors.As(err, &pgerr) {
			code = pgerr.Code
		}
		event := Event{Kind: "error", Code: code, err: err}
		if code == "42501" {
			for id, sub := range g.subs {
				if !sub.readySent {
					sub.readySent = true
					select {
					case sub.ready <- event:
					default:
					}
				} else {
					sendLatest(sub.events, event)
				}
				close(sub.events)
				delete(g.subs, id)
			}
			s.deleteGroupLocked(g)
			g.cancel()
			s.mu.Unlock()
			return
		}
		for _, sub := range g.subs {
			if !sub.readySent {
				sub.readySent = true
				select {
				case sub.ready <- event:
				default:
				}
			} else {
				sendLatest(sub.events, event)
			}
		}
		g.dirty = true
		delay := g.backoff
		if delay < 250*time.Millisecond {
			delay = 250 * time.Millisecond
		}
		if delay < 30*time.Second {
			g.backoff = delay * 2
			if g.backoff > 30*time.Second {
				g.backoff = 30 * time.Second
			}
		}
		s.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-g.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		s.mu.Lock()
		if s.groups[g.key] == g && len(g.subs) > 0 {
			select {
			case g.signal <- struct{}{}:
			default:
			}
		}
		s.mu.Unlock()
	}
}
func (s *Scheduler) waitDebounce(g *group) bool {
	start := time.Now()
	timer := time.NewTimer(g.debounce)
	defer timer.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return false
		case <-g.signal:
			if time.Since(start) >= time.Second {
				return true
			}
			timer.Reset(g.debounce)
		case <-timer.C:
			return true
		}
	}
}
func sendLatest(ch chan Event, event Event) {
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- event:
	default:
	}
}
func normalizePath(path string) string { return strings.ToLower(path) }
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.TrimSuffix(h, ".")
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return strings.Trim(host, "[]")
	}
	return strings.TrimSuffix(host, ".")
}
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func randomID() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(data[:])
}
