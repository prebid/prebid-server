package openrtb2

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoObjectHasAccount(t *testing.T) {
	ex := &mockExchangeVideo{}
	reqBody := readVideoTestFile(t, "sample-requests/video/video_valid_sample.json")
	req := httptest.NewRequest("POST", "/openrtb2/video", strings.NewReader(reqBody))
	deps, _, mod := mockDepsWithMetrics(t, ex)

	deps.VideoAuctionEndpoint(httptest.NewRecorder(), req, nil)

	require.Len(t, mod.videoObjects, 1)
	assert.NotNil(t, mod.videoObjects[0].Account)
}

func TestAmpObjectHasAccount(t *testing.T) {
	inStoredRequest := []byte(`{"id":"some-request-id","site":{"page":"prebid.org"},"imp":[{"id":"some-impression-id","banner":{"format":[{"w":300,"h":250}]},"ext":{"prebid":{"bidder":{"appnexus":{"placementId":12883451}}}}}],"tmax":500}`)
	actualAmpObject, endpoint := ampObjectTestSetup(t, "test", inStoredRequest, false, &mockAmpExchange{})

	endpoint(httptest.NewRecorder(), httptest.NewRequest("GET", "/openrtb2/amp?tag_id=test", nil), nil)

	assert.NotNil(t, actualAmpObject.Account)
}
