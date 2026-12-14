package doohcreativeapproval

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApprovalRefreshCoordinatorCoalescesAndLimitsLookups(t *testing.T) {
	coordinator := newApprovalRefreshCoordinator(1)
	first := approvalRefresh{Key: "first"}
	second := approvalRefresh{Key: "second"}

	claimed, skipped := coordinator.claim([]approvalRefresh{first})
	require.Zero(t, skipped)
	require.Equal(t, []approvalRefresh{first}, claimed)

	duplicate, skipped := coordinator.claim([]approvalRefresh{first})
	assert.Zero(t, skipped)
	assert.Empty(t, duplicate)
	assert.Equal(t, 1, coordinator.active)

	busy, skipped := coordinator.claim([]approvalRefresh{first, second})
	assert.Equal(t, 1, skipped)
	assert.Empty(t, busy)
	coordinator.finish(claimed)

	claimed, skipped = coordinator.claim([]approvalRefresh{second})
	require.Zero(t, skipped)
	require.Equal(t, []approvalRefresh{second}, claimed)
	coordinator.finish(claimed)
}

type panickingApprovalProvider struct{}

func (p *panickingApprovalProvider) Lookup(context.Context, moduleConfig, string, []creativeApproval) (map[string]approvalStatus, []string, error) {
	panic("provider exploded")
}

func TestRunApprovalRefreshRecoversAndReleasesSlot(t *testing.T) {
	for _, tc := range []struct {
		name         string
		panicOnWrite bool
	}{
		{"provider panic", false},
		{"provider and fallback write panic", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := newTestModule(&panickingApprovalProvider{}, nil)
			module.refreshes = newApprovalRefreshCoordinator(1)
			id := "v1:creative"
			refresh := approvalRefresh{Key: module.cfg.cachePrefix + id, Creative: creativeApproval{CreativeApprovalID: id}}
			if tc.panicOnWrite {
				// A cache miss does not consult the clock. The fallback write does.
				module.cache.now = func() time.Time { panic("cache write exploded") }
			} else {
				now := time.Unix(1000, 0)
				module.cache.now = func() time.Time { return now }
				require.NoError(t, module.cache.set(refresh.Key, approvalStatusApproved, 1))
				now = now.Add(time.Second)
			}
			claimed, skipped := module.refreshes.claim([]approvalRefresh{refresh})
			require.Zero(t, skipped)
			require.Len(t, claimed, 1)
			assert.NotPanics(t, func() { module.runApprovalRefresh(module.cfg, "acct", claimed) })
			if !tc.panicOnWrite {
				cached, ok := module.cache.get(refresh.Key)
				require.True(t, ok)
				assert.Equal(t, approvalStatusApproved, cached.Status)
				assert.False(t, cached.RefreshDue)
			}
			assert.Zero(t, module.refreshes.active)
			assert.Empty(t, module.refreshes.inFlight)
			reclaimed, skipped := module.refreshes.claim([]approvalRefresh{refresh})
			require.Zero(t, skipped)
			require.Len(t, reclaimed, 1)
			module.refreshes.finish(reclaimed)
		})
	}
}

func TestScheduleApprovalRefreshWarnsWhenSlotsAreBusy(t *testing.T) {
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	module.refreshes = newApprovalRefreshCoordinator(1)

	busy := approvalRefresh{Key: "busy"}
	occupied, skipped := module.refreshes.claim([]approvalRefresh{busy})
	require.Zero(t, skipped)
	defer module.refreshes.finish(occupied)

	warnings := module.scheduleApprovalRefresh(module.cfg, "acct", []approvalRefresh{busy, {Key: "waiting"}})
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "refresh skipped for 1 creative(s)")
	assert.Contains(t, warnings[0], "max_concurrent_lookups")
	assert.Zero(t, provider.callCount())
}

func TestDelayedRefreshCannotOverwriteNewerDecision(t *testing.T) {
	provider := &fakeApprovalProvider{err: errApprovalProvider}
	module := newTestModule(provider, nil)
	now := time.Unix(1000, 0)
	module.cache.now = func() time.Time { return now }
	key := module.cfg.cachePrefix + creativeApprovalID("acct", "appnexus", "same")
	require.NoError(t, module.cache.set(key, approvalStatusApproved, 1))
	now = now.Add(time.Second)

	_, refreshes, _ := module.planApprovalFilter(module.cfg, "acct", testResponses("appnexus", testBid("same")))
	require.Len(t, refreshes, 1)
	// A second auction refreshes the creative just before the first claims it.
	require.NoError(t, module.cache.set(key, approvalStatusRejected, 60))
	module.scheduleApprovalRefresh(module.cfg, "acct", refreshes)
	waitForApprovalRefreshes(t, module)

	assert.Zero(t, provider.callCount())
	cached, ok := module.cache.get(key)
	require.True(t, ok)
	assert.Equal(t, approvalStatusRejected, cached.Status)
}

func TestRaceShutdownCancelsRefreshAndStopsNewLookups(t *testing.T) {
	started := make(chan struct{}, 1)
	provider := &fakeApprovalProvider{started: started, release: make(chan struct{})}
	module := newTestModule(provider, nil)
	_, refreshes, _ := module.planApprovalFilter(module.cfg, "acct", testResponses("appnexus", testBid("same")))
	module.scheduleApprovalRefresh(module.cfg, "acct", refreshes)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}

	done := make(chan error, 1)
	go func() { done <- module.Shutdown() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("shutdown did not cancel the request")
	}
	assert.Empty(t, module.refreshes.inFlight)
	claimed, skipped := module.refreshes.claim(refreshes)
	assert.Empty(t, claimed)
	assert.Zero(t, skipped)
}
