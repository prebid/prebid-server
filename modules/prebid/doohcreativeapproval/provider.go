package doohcreativeapproval

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

const maxApprovalResponseBytes = 1 << 20

type approvalProvider interface {
	Lookup(context.Context, moduleConfig, string, []creativeApproval) (map[string]approvalStatus, []string, error)
}

type httpApprovalProvider struct {
	client *http.Client
}

func newHTTPApprovalProvider(client *http.Client) *httpApprovalProvider {
	// Reuse the host transport without forwarding account headers on redirects
	// or changing redirect handling for other users of the shared client.
	local := *client
	local.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &httpApprovalProvider{client: &local}
}

func (p *httpApprovalProvider) Lookup(ctx context.Context, cfg moduleConfig, accountID string, creatives []creativeApproval) (map[string]approvalStatus, []string, error) {
	if len(creatives) == 0 {
		return nil, nil, nil
	}

	requestPayload := approvalRequest{
		AccountID: accountID,
		Creatives: creatives,
	}
	body, err := jsonutil.Marshal(requestPayload)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal approval request: %w", err)
	}

	requestCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build approval request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for name, value := range cfg.Headers {
		req.Header.Set(name, value)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to execute approval request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Drain small error pages for connection reuse, but bound the work.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("approval endpoint returned status %d", resp.StatusCode)
	}

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxApprovalResponseBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read approval response: %w", err)
	}
	if len(responseBody) > maxApprovalResponseBytes {
		return nil, nil, fmt.Errorf("approval response exceeds %d bytes", maxApprovalResponseBytes)
	}

	var response approvalResponse
	if err := jsonutil.UnmarshalValid(responseBody, &response); err != nil {
		return nil, nil, fmt.Errorf("failed to parse approval response: %w", err)
	}

	statuses, warnings := parseApprovalResponse(response, creatives)
	return statuses, warnings, nil
}

func parseApprovalResponse(response approvalResponse, requestedCreatives []creativeApproval) (map[string]approvalStatus, []string) {
	seen := make(map[string]bool, len(requestedCreatives))
	for _, creative := range requestedCreatives {
		seen[creative.CreativeApprovalID] = false
	}

	statuses := make(map[string]approvalStatus, len(requestedCreatives))
	var emptyIDs, unsolicited, duplicates, unsupported int
	missing := len(seen)
	for _, creative := range response.Creatives {
		id := creative.CreativeApprovalID
		duplicate, requested := seen[id]
		switch {
		case id == "":
			emptyIDs++
		case !requested:
			unsolicited++
		case duplicate:
			duplicates++
			delete(statuses, id)
		default:
			seen[id] = true
			missing--
			if isValidApprovalStatus(creative.Status) {
				statuses[id] = creative.Status
			} else {
				unsupported++
			}
		}
	}

	// Bound logging for malformed batches regardless of the number of entries.
	var warnings []string
	for _, issue := range []struct {
		count  int
		reason string
	}{
		{emptyIDs, "empty creative_approval_id"},
		{unsolicited, "unsolicited creative_approval_id"},
		{duplicates, "duplicate creative_approval_id"},
		{unsupported, "unsupported status"},
		{missing, "missing decision"},
	} {
		if issue.count > 0 {
			warnings = append(warnings, fmt.Sprintf("%s (count %d)", issue.reason, issue.count))
		}
	}
	return statuses, warnings
}
