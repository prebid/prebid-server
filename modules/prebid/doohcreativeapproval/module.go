package doohcreativeapproval

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/prebid/prebid-server/v4/hooks/hookexecution"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/modules/moduledeps"
)

const configContextKey = "doohcreativeapproval.config"

var _ hookstage.ProcessedAuctionRequest = (*Module)(nil)
var _ hookstage.AllProcessedBidResponses = (*Module)(nil)

// Builder creates the shared cache and lookup coordinator for this PBS process.
func Builder(rawConfig json.RawMessage, deps moduledeps.ModuleDeps) (interface{}, error) {
	cfg, err := parseModuleConfig(rawConfig)
	if err != nil {
		return nil, err
	}

	client := deps.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}

	return &Module{
		cfg:       cfg,
		provider:  newHTTPApprovalProvider(client),
		cache:     newApprovalCache(cfg.CacheSizeBytes),
		refreshes: newApprovalRefreshCoordinator(cfg.MaxConcurrentLookups),
	}, nil
}

// Module filters DOOH bids using publisher decisions from earlier lookups.
type Module struct {
	cfg       moduleConfig
	provider  approvalProvider
	cache     *approvalCache
	refreshes *approvalRefreshCoordinator
}

// HandleProcessedAuctionHook resolves account settings once for eligible auctions.
func (m *Module) HandleProcessedAuctionHook(
	_ context.Context,
	miCtx hookstage.ModuleInvocationContext,
	payload hookstage.ProcessedAuctionRequestPayload,
) (hookstage.HookResult[hookstage.ProcessedAuctionRequestPayload], error) {
	result := hookstage.HookResult[hookstage.ProcessedAuctionRequestPayload]{}
	if payload.Request == nil || payload.Request.BidRequest == nil || payload.Request.DOOH == nil {
		return result, nil
	}

	cfg, err := applyAccountConfig(m.cfg, miCtx.AccountConfig)
	if err != nil {
		return result, hookexecution.NewFailure("DOOH creative approval account %q: %s", miCtx.AccountID, err)
	}
	if !cfg.Enabled {
		return result, nil
	}
	if cfg.Endpoint == "" {
		result.Warnings = append(result.Warnings, "DOOH creative approval endpoint is not configured")
		return result, nil
	}

	result.ModuleContext = hookstage.NewModuleContext()
	result.ModuleContext.Set(configContextKey, cfg)
	return result, nil
}

// HandleAllProcessedBidResponsesHook schedules refreshes for future auctions.
// Only a mutation may change the current auction's bids.
func (m *Module) HandleAllProcessedBidResponsesHook(
	_ context.Context,
	miCtx hookstage.ModuleInvocationContext,
	payload hookstage.AllProcessedBidResponsesPayload,
) (hookstage.HookResult[hookstage.AllProcessedBidResponsesPayload], error) {
	result := hookstage.HookResult[hookstage.AllProcessedBidResponsesPayload]{}
	value, _ := miCtx.ModuleContext.Get(configContextKey)
	cfg, active := value.(moduleConfig)
	if !active || len(payload.Responses) == 0 {
		return result, nil
	}

	filter, refreshes, warnings := m.planApprovalFilter(cfg, miCtx.AccountID, payload.Responses)
	result.Warnings = append(warnings, m.scheduleApprovalRefresh(cfg, miCtx.AccountID, refreshes)...)
	if len(filter) > 0 {
		result.ChangeSet.AddMutation(filter.apply, hookstage.MutationUpdate, "responses", "bids")
	}
	return result, nil
}
