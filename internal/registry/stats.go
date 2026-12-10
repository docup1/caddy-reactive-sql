package registry

import "time"

type Stats struct {
	Groups            int
	Subscribers       int
	Refreshes         uint64
	RefreshErrors     uint64
	CoalescedTriggers uint64
	RefreshDuration   time.Duration
}

func (s *Scheduler) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := Stats{Refreshes: s.refreshes, RefreshErrors: s.refreshErrors, CoalescedTriggers: s.coalescedTriggers, RefreshDuration: time.Duration(s.refreshNanos)}
	for _, g := range s.groups {
		stats.Groups++
		stats.Subscribers += len(g.subs)
	}
	return stats
}
