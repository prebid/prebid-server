package doohcreativeapproval

import (
	"context"
	"fmt"
	"sync"

	"github.com/prebid/prebid-server/v4/logger"
)

type approvalRefresh struct {
	Key      string
	Creative creativeApproval
}

type approvalRefreshCoordinator struct {
	mu       sync.Mutex
	inFlight map[string]struct{}
	active   int
	limit    int
	wg       sync.WaitGroup
	ctx      context.Context
	cancel   context.CancelFunc
}

func newApprovalRefreshCoordinator(maxConcurrent int) *approvalRefreshCoordinator {
	ctx, cancel := context.WithCancel(context.Background())
	return &approvalRefreshCoordinator{
		inFlight: make(map[string]struct{}),
		limit:    maxConcurrent,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// claim takes ownership of a batch of unique creatives. Already-running
// lookups are coalesced and do not count towards the capacity warning.
func (c *approvalRefreshCoordinator) claim(refreshes []approvalRefresh) (claimed []approvalRefresh, skipped int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil {
		return nil, 0
	}

	claimed = refreshes[:0]
	for _, refresh := range refreshes {
		if _, ok := c.inFlight[refresh.Key]; ok {
			continue
		}
		if c.active == c.limit {
			skipped++
			continue
		}
		c.inFlight[refresh.Key] = struct{}{}
		claimed = append(claimed, refresh)
	}
	if len(claimed) > 0 {
		c.active++
		c.wg.Add(1)
	}
	return claimed, skipped
}

func (c *approvalRefreshCoordinator) finish(refreshes []approvalRefresh) {
	c.mu.Lock()
	for _, refresh := range refreshes {
		delete(c.inFlight, refresh.Key)
	}
	c.active--
	c.mu.Unlock()
	c.wg.Done()
}

// Shutdown cancels outstanding HTTP requests and prevents new claims before waiting.
func (m *Module) Shutdown() error {
	c := m.refreshes
	c.mu.Lock()
	c.cancel()
	c.mu.Unlock()
	c.wg.Wait()
	return nil
}

func (m *Module) scheduleApprovalRefresh(cfg moduleConfig, accountID string, refreshes []approvalRefresh) []string {
	if len(refreshes) == 0 {
		return nil
	}
	claimed, skipped := m.refreshes.claim(refreshes)
	if skipped > 0 {
		return []string{fmt.Sprintf("DOOH creative approval refresh skipped for %d creative(s) because max_concurrent_lookups was reached", skipped)}
	}
	if len(claimed) > 0 {
		go m.runApprovalRefresh(cfg, accountID, claimed)
	}
	return nil
}

func (m *Module) runApprovalRefresh(cfg moduleConfig, accountID string, refreshes []approvalRefresh) {
	defer m.refreshes.finish(refreshes)
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.Errorf("DOOH creative approval refresh panicked: %v", recovered)
		}
	}()

	// Another auction may have finished a refresh between the original cache
	// read and our claim. Never undo that decision with an older fallback.
	creatives := make([]creativeApproval, 0, len(refreshes))
	for _, refresh := range refreshes {
		if cached, ok := m.cache.get(refresh.Key); ok && !cached.RefreshDue {
			continue
		}
		creatives = append(creatives, refresh.Creative)
	}
	if len(creatives) == 0 {
		return
	}

	statuses := m.lookupApprovals(cfg, accountID, creatives)
	for _, creative := range creatives {
		id := creative.CreativeApprovalID
		key := cfg.cachePrefix + id
		status := statuses[id]
		ttl := cfg.PendingTTLSeconds
		if isValidApprovalStatus(status) {
			ttl = ttlForStatus(cfg, status)
		} else {
			// Retain the last decision but retry failures on the pending interval.
			status = approvalStatusPending
			if cached, ok := m.cache.get(key); ok {
				status = cached.Status
			}
		}
		if err := m.cache.set(key, status, ttl); err != nil {
			logger.Warnf("DOOH creative approval cache write failed for creative_approval_id %s: %s", id, err)
		}
	}
}

// A panicking provider follows the same fallback path as a failed request.
func (m *Module) lookupApprovals(cfg moduleConfig, accountID string, creatives []creativeApproval) map[string]approvalStatus {
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.Errorf("DOOH creative approval lookup panicked: %v", recovered)
		}
	}()
	statuses, warnings, err := m.provider.Lookup(m.refreshes.ctx, cfg, accountID, creatives)
	for _, warning := range warnings {
		logger.Warnf("DOOH creative approval lookup for account %q: %s", accountID, warning)
	}
	if err != nil {
		logger.Warnf("DOOH creative approval lookup failed for account %q: %s", accountID, err)
		return nil
	}
	return statuses
}
