package registry

import "sync"

// GenerationSet sends invalidations to every overlapping Caddy generation.
type GenerationSet struct {
	mu         sync.RWMutex
	schedulers map[*Scheduler]struct{}
}

func NewGenerationSet() *GenerationSet {
	return &GenerationSet{schedulers: make(map[*Scheduler]struct{})}
}
func (g *GenerationSet) Register(s *Scheduler) {
	if s == nil {
		return
	}
	g.mu.Lock()
	g.schedulers[s] = struct{}{}
	g.mu.Unlock()
}
func (g *GenerationSet) Unregister(s *Scheduler) { g.mu.Lock(); delete(g.schedulers, s); g.mu.Unlock() }
func (g *GenerationSet) Trigger(host, path string) {
	g.mu.RLock()
	list := make([]*Scheduler, 0, len(g.schedulers))
	for s := range g.schedulers {
		list = append(list, s)
	}
	g.mu.RUnlock()
	for _, s := range list {
		s.Trigger(host, path)
	}
}
