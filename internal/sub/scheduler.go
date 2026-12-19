package sub

import (
	"context"
	"sync"
	"time"

	"boxarchive/internal/config"
)

const (
	defaultStartupDelay = 3 * time.Second
	defaultTickInterval = time.Minute
)

// Scheduler periodically checks subscriptions with AutoUpdate enabled and
// performs catch-up updates on startup for overdue entries.
type Scheduler struct {
	store        *config.Store
	updater      *Updater
	startupDelay time.Duration
	tickInterval time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewScheduler constructs an auto-update Scheduler.
func NewScheduler(store *config.Store, updater *Updater) *Scheduler {
	return &Scheduler{
		store:        store,
		updater:      updater,
		startupDelay: defaultStartupDelay,
		tickInterval: defaultTickInterval,
	}
}

// Start begins background scheduling until Stop is called or parent ctx cancels.
func (s *Scheduler) Start(parent context.Context) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.wg.Add(1)
	s.mu.Unlock()

	go s.loop(ctx)
}

// Stop stops the scheduler and waits for its goroutine to exit.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		s.wg.Wait()
	}
}

func (s *Scheduler) loop(ctx context.Context) {
	defer s.wg.Done()

	startupTimer := time.NewTimer(s.startupDelay)
	select {
	case <-ctx.Done():
		startupTimer.Stop()
		return
	case <-startupTimer.C:
		s.RunDue(ctx)
	}

	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.RunDue(ctx)
		}
	}
}

// RunDue checks all subscriptions and updates any that are auto-update enabled
// and past their update interval (or never downloaded).
func (s *Scheduler) RunDue(ctx context.Context) {
	snap := s.store.Snapshot()
	now := time.Now()
	for _, sub := range snap.Subscriptions {
		if ctx.Err() != nil {
			return
		}
		if !IsDue(sub, now) {
			continue
		}
		s.updater.Update(ctx, sub.ID)
	}
}

// IsDue reports whether sub should be automatically updated at now.
func IsDue(sub config.Subscription, now time.Time) bool {
	if !sub.AutoUpdate {
		return false
	}
	if !sub.HasConfig || sub.LastUpdated.IsZero() {
		return true
	}
	hours := sub.IntervalHours
	if hours <= 0 {
		hours = config.DefaultIntervalHours
	}
	return now.Sub(sub.LastUpdated) >= time.Duration(hours)*time.Hour
}
