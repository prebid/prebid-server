package doohcreativeapproval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/hooks/hookexecution"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/modules/moduledeps"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuilder(t *testing.T) {
	module, err := Builder(json.RawMessage(`{
		"enabled": true,
		"endpoint": "http://approval.example.com",
		"cache_size_bytes": 1048576,
		"max_concurrent_lookups": 2
	}`), moduledeps.ModuleDeps{HTTPClient: http.DefaultClient})

	require.NoError(t, err)
	creativeApprovalModule, ok := module.(*Module)
	require.True(t, ok)
	assert.Equal(t, "http://approval.example.com", creativeApprovalModule.cfg.Endpoint)
	assert.NotNil(t, creativeApprovalModule.provider)
	assert.NotNil(t, creativeApprovalModule.cache)
	assert.Equal(t, 2, creativeApprovalModule.refreshes.limit)
}

func TestBuilderInvalidConfig(t *testing.T) {
	module, err := Builder(json.RawMessage(`{"timeout_ms":-1}`), moduledeps.ModuleDeps{})

	require.Error(t, err)
	assert.Nil(t, module)
}

func TestModuleImplementsHooks(t *testing.T) {
	module := &Module{}

	assert.Implements(t, (*hookstage.ProcessedAuctionRequest)(nil), module)
	assert.Implements(t, (*hookstage.AllProcessedBidResponses)(nil), module)
}

func TestHandleProcessedAuctionHookActivation(t *testing.T) {
	tests := []struct {
		name          string
		module        *Module
		accountConfig json.RawMessage
		request       *openrtb_ext.RequestWrapper
		active        bool
		warnings      []string
	}{
		{
			name:    "dooh-active",
			module:  &Module{cfg: testModuleConfig()},
			request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{ID: "screen"}}},
			active:  true,
		},
		{
			name:          "non-DOOH ignores invalid account configuration",
			module:        &Module{},
			accountConfig: json.RawMessage(`{"timeout_ms":-1}`),
			request:       &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{Site: &openrtb2.Site{}}},
		},
		{
			name:    "site-inactive",
			module:  &Module{cfg: testModuleConfig()},
			request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{Site: &openrtb2.Site{ID: "site"}}},
			active:  false,
		},
		{
			name:    "app-inactive",
			module:  &Module{cfg: testModuleConfig()},
			request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{App: &openrtb2.App{ID: "app"}}},
			active:  false,
		},
		{
			name:    "nil-request-inactive",
			module:  &Module{cfg: testModuleConfig()},
			request: nil,
			active:  false,
		},
		{
			name:          "account-disabled",
			module:        &Module{cfg: testModuleConfig()},
			accountConfig: json.RawMessage(`{"enabled":false}`),
			request:       &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{ID: "screen"}}},
			active:        false,
		},
		{
			name:     "missing-endpoint",
			module:   &Module{cfg: moduleConfig{Enabled: true}},
			request:  &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{ID: "screen"}}},
			active:   false,
			warnings: []string{"DOOH creative approval endpoint is not configured"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := test.module.HandleProcessedAuctionHook(context.Background(), hookstage.ModuleInvocationContext{AccountConfig: test.accountConfig}, hookstage.ProcessedAuctionRequestPayload{Request: test.request})

			require.NoError(t, err)
			assert.Equal(t, test.warnings, result.Warnings)
			_, active := result.ModuleContext.Get(configContextKey)
			assert.Equal(t, test.active, active)
		})
	}
}

func TestHandleProcessedAuctionHookInvalidAccountConfig(t *testing.T) {
	module := &Module{cfg: testModuleConfig()}

	_, err := module.HandleProcessedAuctionHook(
		context.Background(),
		hookstage.ModuleInvocationContext{AccountConfig: json.RawMessage(`{"timeout_ms":-1}`)},
		hookstage.ProcessedAuctionRequestPayload{Request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{ID: "screen"}}}},
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout_ms cannot be negative")
}

func TestHandleAllProcessedBidResponsesHookNoActiveContext(t *testing.T) {
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(openrtb_ext.BidderName("appnexus"), testBid("cr-1"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: "acct"}, payload)

	require.NoError(t, err)
	assert.Empty(t, result.ChangeSet.Mutations())
	assert.Equal(t, 0, provider.callCount())
}

func TestHandleAllProcessedBidResponsesHookUsesLookupResultsOnLaterAuctions(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	approvedID := creativeApprovalID(accountID, bidder, "approved")
	rejectedID := creativeApprovalID(accountID, bidder, "rejected")
	provider := &fakeApprovalProvider{
		statuses: map[string]approvalStatus{
			approvedID: approvalStatusApproved,
			rejectedID: approvalStatusRejected,
		},
	}
	module := newTestModule(provider, nil)

	firstPayload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("approved"), testBid("rejected"))}
	firstResult, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, firstPayload)
	firstPayload = applyAllProcessedMutations(firstPayload, firstResult)

	require.NoError(t, err)
	assert.NotContains(t, firstPayload.Responses, bidder)
	waitForApprovalRefreshes(t, module)

	secondPayload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("approved"), testBid("rejected"))}
	secondResult, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, secondPayload)
	secondPayload = applyAllProcessedMutations(secondPayload, secondResult)

	require.NoError(t, err)
	assert.Len(t, secondResult.ChangeSet.Mutations(), 1)
	require.Contains(t, secondPayload.Responses, bidder)
	require.Len(t, secondPayload.Responses[bidder].Bids, 1)
	assert.Equal(t, "approved", secondPayload.Responses[bidder].Bids[0].Bid.CrID)
	assert.Equal(t, 1, provider.callCount())
}

func TestHandleAllProcessedBidResponsesHookMissingResponseCachesPending(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "missing")
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("missing"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)
	payload = applyAllProcessedMutations(payload, result)

	require.NoError(t, err)
	assert.Len(t, result.ChangeSet.Mutations(), 1)
	assert.NotContains(t, payload.Responses, bidder)
	waitForApprovalRefreshes(t, module)
	lookup, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	assert.True(t, ok)
	assert.Equal(t, approvalStatusPending, lookup.Status)
	assert.False(t, lookup.RefreshDue)
}

func TestHandleAllProcessedBidResponsesHookProviderErrorCachesPending(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "error")
	provider := &fakeApprovalProvider{err: errApprovalProvider}
	module := newTestModule(provider, nil)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("error"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)
	payload = applyAllProcessedMutations(payload, result)

	require.NoError(t, err)
	assert.NotContains(t, payload.Responses, bidder)
	waitForApprovalRefreshes(t, module)
	lookup, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	assert.True(t, ok)
	assert.Equal(t, approvalStatusPending, lookup.Status)
	assert.Equal(t, 1, provider.callCount())
}

func TestHandleAllProcessedBidResponsesHookUsesCachedApproval(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "cached")
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	module.cache.set(module.cfg.cachePrefix+creativeID, approvalStatusApproved, 60)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("cached"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)

	require.NoError(t, err)
	assert.Empty(t, result.ChangeSet.Mutations())
	assert.Equal(t, 0, provider.callCount())
}

func TestHandleAllProcessedBidResponsesHookUsesStaleCachedApprovalOnProviderError(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "stale-approved")
	now := time.Unix(1000, 0)
	provider := &fakeApprovalProvider{err: errApprovalProvider}
	cache := newApprovalCache(1024 * 1024)
	cache.now = func() time.Time {
		return now
	}
	module := newTestModule(provider, cache)
	require.NoError(t, module.cache.set(module.cfg.cachePrefix+creativeID, approvalStatusApproved, 1))
	now = now.Add(2 * time.Second)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("stale-approved"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)

	require.NoError(t, err)
	assert.Empty(t, result.ChangeSet.Mutations())
	assert.Empty(t, result.Warnings)
	waitForApprovalRefreshes(t, module)
	assert.Equal(t, 1, provider.callCount())

	lookup, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	require.True(t, ok)
	assert.Equal(t, approvalStatusApproved, lookup.Status)
	assert.False(t, lookup.RefreshDue)

	now = now.Add(time.Duration(module.cfg.PendingTTLSeconds) * time.Second)
	lookup, ok = module.cache.get(module.cfg.cachePrefix + creativeID)
	require.True(t, ok)
	assert.True(t, lookup.RefreshDue, "a failed lookup must retry before another full approval interval")
	assert.Equal(t, approvalStatusApproved, lookup.Status)
}

func TestHandleAllProcessedBidResponsesHookUsesStaleStatusUntilRefreshCompletes(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "fresh-rejected")
	now := time.Unix(1000, 0)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &fakeApprovalProvider{
		statuses: map[string]approvalStatus{
			creativeID: approvalStatusRejected,
		},
		started: started,
		release: release,
	}
	cache := newApprovalCache(1024 * 1024)
	cache.now = func() time.Time {
		return now
	}
	module := newTestModule(provider, cache)
	require.NoError(t, module.cache.set(module.cfg.cachePrefix+creativeID, approvalStatusApproved, 1))
	now = now.Add(2 * time.Second)
	firstPayload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("fresh-rejected"))}

	firstResult, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, firstPayload)

	require.NoError(t, err)
	assert.Empty(t, firstResult.ChangeSet.Mutations())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("approval refresh did not start")
	}

	secondPayload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("fresh-rejected"))}
	secondResult, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, secondPayload)
	require.NoError(t, err)
	assert.Empty(t, secondResult.ChangeSet.Mutations())
	assert.Equal(t, 1, provider.callCount())

	close(release)
	waitForApprovalRefreshes(t, module)

	thirdPayload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("fresh-rejected"))}
	thirdResult, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, thirdPayload)
	thirdPayload = applyAllProcessedMutations(thirdPayload, thirdResult)
	require.NoError(t, err)
	assert.NotContains(t, thirdPayload.Responses, bidder)

	lookup, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	require.True(t, ok)
	assert.Equal(t, approvalStatusRejected, lookup.Status)
	assert.False(t, lookup.RefreshDue)
}

func TestHandleAllProcessedBidResponsesHookKeepsStaleStatusForIncompleteRefresh(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "stale-approved")
	now := time.Unix(1000, 0)
	cache := newApprovalCache(1024 * 1024)
	cache.now = func() time.Time { return now }
	module := newTestModule(&fakeApprovalProvider{}, cache)
	require.NoError(t, module.cache.set(module.cfg.cachePrefix+creativeID, approvalStatusApproved, 1))
	now = now.Add(2 * time.Second)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("stale-approved"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)

	require.NoError(t, err)
	assert.Empty(t, result.ChangeSet.Mutations())
	waitForApprovalRefreshes(t, module)
	lookup, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	require.True(t, ok)
	assert.Equal(t, approvalStatusApproved, lookup.Status)
	assert.False(t, lookup.RefreshDue)
}

func TestRaceHandleAllProcessedBidResponsesHookCoalescesConcurrentMisses(t *testing.T) {
	const requests = 20
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "same")
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &fakeApprovalProvider{
		statuses: map[string]approvalStatus{creativeID: approvalStatusApproved},
		started:  started,
		release:  release,
	}
	module := newTestModule(provider, nil)

	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("same"))}
			result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)
			if err != nil {
				errs <- err
				return
			}
			payload = applyAllProcessedMutations(payload, result)
			if _, ok := payload.Responses[bidder]; ok {
				errs <- fmt.Errorf("first-seen creative was not suppressed")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("approval refresh did not start")
	}
	assert.Equal(t, 1, provider.callCount())
	close(release)
	waitForApprovalRefreshes(t, module)
}

func TestHandleAllProcessedBidResponsesHookSuppressesUnknownWhenCacheWriteFails(t *testing.T) {
	accountID := "acct"
	bidder := openrtb_ext.BidderName("appnexus")
	creativeID := creativeApprovalID(accountID, bidder, "approved")
	provider := &fakeApprovalProvider{
		statuses: map[string]approvalStatus{
			creativeID: approvalStatusApproved,
		},
	}
	module := newTestModule(provider, newApprovalCache(minimumCacheSizeBytes))
	// Force a real FreeCache write error by exceeding the segment entry limit.
	module.cfg.cachePrefix = strings.Repeat("x", 1024)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses(bidder, testBid("approved"))}

	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: accountID, ModuleContext: testActiveModuleContext(module.cfg)}, payload)
	payload = applyAllProcessedMutations(payload, result)

	require.NoError(t, err)
	assert.NotContains(t, payload.Responses, bidder)
	assert.Empty(t, result.Warnings)
	waitForApprovalRefreshes(t, module)
	assert.Equal(t, 1, provider.callCount())
	_, ok := module.cache.get(module.cfg.cachePrefix + creativeID)
	assert.False(t, ok)
}

func TestEmptyAccountEndpoint(t *testing.T) {
	module := &Module{cfg: testModuleConfig()}
	payload := hookstage.ProcessedAuctionRequestPayload{Request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{}}}}
	for _, config := range []string{`{"endpoint":""}`, `{"endpoint":"  "}`} {
		result, err := module.HandleProcessedAuctionHook(context.Background(), hookstage.ModuleInvocationContext{AccountID: "acct", AccountConfig: json.RawMessage(config)}, payload)
		require.ErrorAs(t, err, &hookexecution.FailureError{})
		assert.ErrorContains(t, err, `account "acct": account endpoint is empty`)
		assert.Nil(t, result.ModuleContext)
	}

	disabled, err := module.HandleProcessedAuctionHook(context.Background(), hookstage.ModuleInvocationContext{AccountConfig: json.RawMessage(`{"enabled":false,"endpoint":""}`)}, payload)
	require.NoError(t, err)
	assert.Nil(t, disabled.ModuleContext)
	assert.Empty(t, disabled.Warnings)
}

func TestApprovalEndpointSwitch(t *testing.T) {
	id := creativeApprovalID("acct", "appnexus", "same")
	provider := &fakeApprovalProvider{statuses: map[string]approvalStatus{id: approvalStatusRejected}}
	module := newTestModule(provider, nil)
	hostKey := module.cfg.cachePrefix + id
	require.NoError(t, module.cache.set(hostKey, approvalStatusApproved, 60))

	// Simulate a late request to the original endpoint. It must not coalesce
	// the new service's lookup for the very same publisher-facing ID.
	claimed, skipped := module.refreshes.claim([]approvalRefresh{{Key: hostKey}})
	require.Zero(t, skipped)
	ctx := context.Background()
	mi := hookstage.ModuleInvocationContext{AccountID: "acct", AccountConfig: json.RawMessage(`{"endpoint":"https://other.example.org"}`)}
	req := hookstage.ProcessedAuctionRequestPayload{Request: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{DOOH: &openrtb2.DOOH{}}}}
	activation, err := module.HandleProcessedAuctionHook(ctx, mi, req)
	require.NoError(t, err)
	mi.ModuleContext = activation.ModuleContext
	mi.AccountConfig = nil // the second hook uses the settings resolved by the first
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses("appnexus", testBid("same"))}
	result, err := module.HandleAllProcessedBidResponsesHook(ctx, mi, payload)
	require.NoError(t, err)
	assert.Empty(t, applyAllProcessedMutations(payload, result).Responses)
	module.refreshes.finish(claimed)
	waitForApprovalRefreshes(t, module)

	require.Equal(t, 1, provider.callCount())
	require.Len(t, provider.creatives, 1)
	assert.Equal(t, id, provider.creatives[0].CreativeApprovalID)
	hostStatus, ok := module.cache.get(hostKey)
	require.True(t, ok)
	assert.Equal(t, approvalStatusApproved, hostStatus.Status)
	value, _ := mi.ModuleContext.Get(configContextKey)
	otherStatus, ok := module.cache.get(value.(moduleConfig).cachePrefix + id)
	require.True(t, ok)
	assert.Equal(t, approvalStatusRejected, otherStatus.Status)
}

func TestApprovalHookReportsSaturation(t *testing.T) {
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	module.refreshes = newApprovalRefreshCoordinator(1)
	now := time.Unix(1000, 0)
	module.cache.now = func() time.Time { return now }
	key := module.cfg.cachePrefix + creativeApprovalID("acct", "appnexus", "approved")
	require.NoError(t, module.cache.set(key, approvalStatusApproved, 1))
	now = now.Add(time.Second)
	claimed, skipped := module.refreshes.claim([]approvalRefresh{{Key: "busy"}})
	require.Zero(t, skipped)
	defer module.refreshes.finish(claimed)

	mi := hookstage.ModuleInvocationContext{AccountID: "acct", ModuleContext: testActiveModuleContext(module.cfg)}
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses("appnexus", testBid("approved"), testBid("new"))}
	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), mi, payload)
	require.NoError(t, err)
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], "max_concurrent_lookups")
	payload = applyAllProcessedMutations(payload, result)
	require.Len(t, payload.Responses["appnexus"].Bids, 1)
	assert.Equal(t, "approved", payload.Responses["appnexus"].Bids[0].Bid.CrID)
	assert.Zero(t, provider.callCount())
}
