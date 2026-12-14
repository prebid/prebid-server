package doohcreativeapproval

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prebid/prebid-server/v4/util/jsonutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPApprovalProviderLookup(t *testing.T) {
	var gotRequest approvalRequest
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Equal(t, "secret", r.Header.Get("X-Test-Auth"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&gotRequest))

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"creatives":[{"creative_approval_id":"v1:approved","status":"approved"}]}`)),
			Header:     make(http.Header),
		}, nil
	})}

	cfg := testModuleConfig()
	cfg.Endpoint = "http://approval.example.com"
	cfg.Headers = map[string]string{"X-Test-Auth": "secret"}
	provider := newHTTPApprovalProvider(client)

	statuses, warnings, err := provider.Lookup(context.Background(), cfg, "acct", []creativeApproval{{
		CreativeApprovalID: "v1:approved",
		Bidder:             "appnexus",
		CreativeID:         "cr-123",
	}})

	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, "acct", gotRequest.AccountID)
	require.Len(t, gotRequest.Creatives, 1)
	assert.Equal(t, "v1:approved", gotRequest.Creatives[0].CreativeApprovalID)
	assert.Equal(t, map[string]approvalStatus{"v1:approved": approvalStatusApproved}, statuses)
}

func TestHTTPApprovalProviderLookupErrors(t *testing.T) {
	tests := []struct {
		name        string
		handler     http.HandlerFunc
		expectedErr string
	}{
		{
			name: "non-2xx",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "nope", http.StatusInternalServerError)
			},
			expectedErr: "approval endpoint returned status 500",
		},
		{
			name: "malformed-json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`not-json`))
			},
			expectedErr: "failed to parse approval response",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := testModuleConfig()
			cfg.Endpoint = "http://approval.example.com"
			provider := newHTTPApprovalProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				recorder := httptest.NewRecorder()
				test.handler(recorder, r)
				return recorder.Result(), nil
			})})

			_, _, err := provider.Lookup(context.Background(), cfg, "acct", []creativeApproval{{CreativeApprovalID: "v1:creative"}})

			require.Error(t, err)
			assert.Contains(t, err.Error(), test.expectedErr)
		})
	}
}

func TestHTTPApprovalProviderTimeout(t *testing.T) {
	cfg := testModuleConfig()
	cfg.Endpoint = "http://approval.example.com"
	cfg.TimeoutMS = 1
	provider := newHTTPApprovalProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		select {
		case <-time.After(50 * time.Millisecond):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})})

	_, _, err := provider.Lookup(context.Background(), cfg, "acct", []creativeApproval{{CreativeApprovalID: "v1:creative"}})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to execute approval request")
}

func TestParseApprovalResponseWarnings(t *testing.T) {
	responseBody := []byte(`{
		"creatives": [
			{"creative_approval_id": "", "status": "approved"},
			{"creative_approval_id": "v1:unknown", "status": "approved"},
			{"creative_approval_id": "v1:bad-status", "status": "maybe"},
			{"creative_approval_id": "v1:approved", "status": "approved"},
			{"creative_approval_id": "v1:approved", "status": "rejected"}
		]
	}`)
	var response approvalResponse
	require.NoError(t, jsonutil.UnmarshalValid(responseBody, &response))

	statuses, warnings := parseApprovalResponse(response, []creativeApproval{
		{CreativeApprovalID: "v1:approved"},
		{CreativeApprovalID: "v1:bad-status"},
	})

	assert.Empty(t, statuses)
	assert.Len(t, warnings, 4)
}

func TestParseApprovalResponseInvalidatesDuplicateAfterInvalidStatus(t *testing.T) {
	statuses, warnings := parseApprovalResponse(approvalResponse{Creatives: []creativeApprovalResult{
		{CreativeApprovalID: "v1:creative", Status: "unsupported"},
		{CreativeApprovalID: "v1:creative", Status: approvalStatusApproved},
	}}, []creativeApproval{{CreativeApprovalID: "v1:creative"}})

	assert.Empty(t, statuses)
	assert.Len(t, warnings, 2)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestApprovalResponseBodyLimits(t *testing.T) {
	const limit = maxApprovalResponseBytes
	// The first MiB is valid JSON. A truncated read must not accept the prefix.
	valid := `{"creatives":[{"creative_approval_id":"id","status":"approved"}]}`
	body := valid + strings.Repeat(" ", limit-len(valid))
	for _, tc := range []struct {
		name         string
		code         int
		body         string
		expectedRead int
		wantErr      string
	}{
		{"exact limit", http.StatusOK, body, limit, ""},
		{"too large", http.StatusOK, body + "!", limit + 1, "exceeds"},
		{"large error", http.StatusTooManyRequests, body, 4096, "status 429"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := strings.NewReader(tc.body)
			provider := newHTTPApprovalProvider(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(reader)}, nil
			})})
			statuses, _, err := provider.Lookup(context.Background(), testModuleConfig(), "acct", []creativeApproval{{CreativeApprovalID: "id"}})
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, approvalStatusApproved, statuses["id"])
			} else {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Empty(t, statuses)
			}
			assert.Equal(t, tc.expectedRead, len(tc.body)-reader.Len())
		})
	}
}

func TestHTTPApprovalRedirect(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://other.example.org"}}, Body: http.NoBody}, nil
	})}
	provider := newHTTPApprovalProvider(client)
	_, _, err := provider.Lookup(context.Background(), testModuleConfig(), "acct", []creativeApproval{{CreativeApprovalID: "id"}})
	require.ErrorContains(t, err, "status 307")
	assert.Equal(t, 1, calls)
	assert.Nil(t, client.CheckRedirect)
}

func TestApprovalBatchWarnings(t *testing.T) {
	response := approvalResponse{Creatives: []creativeApprovalResult{
		{CreativeApprovalID: "good", Status: approvalStatusApproved},
		{CreativeApprovalID: "bad", Status: approvalStatusApproved},
		{CreativeApprovalID: "bad", Status: approvalStatusRejected},
		{CreativeApprovalID: "bad", Status: approvalStatusApproved},
		{CreativeApprovalID: "other", Status: approvalStatusRejected},
	}}
	statuses, warnings := parseApprovalResponse(response, []creativeApproval{
		{CreativeApprovalID: "good"}, {CreativeApprovalID: "bad"}, {CreativeApprovalID: "missing"},
	})
	assert.Equal(t, map[string]approvalStatus{"good": approvalStatusApproved}, statuses)
	assert.ElementsMatch(t, []string{"unsolicited creative_approval_id (count 1)", "duplicate creative_approval_id (count 2)", "missing decision (count 1)"}, warnings)
}
