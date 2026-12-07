package seedtag

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

const timeoutNotificationEndpoint = "https://s.seedtag.com/se/hb/timeout"

type adapter struct {
	endpoint string
}

var _ adapters.TimeoutBidder = (*adapter)(nil)

// timeoutBidRequest is the slice of the outgoing OpenRTB request needed to report a timeout.
type timeoutBidRequest struct {
	TMax   int64 `json:"tmax,omitempty"`
	Source struct {
		TID string `json:"tid,omitempty"`
	} `json:"source,omitempty"`
	App *struct {
		Bundle string `json:"bundle,omitempty"`
	} `json:"app,omitempty"`
	Site *struct {
		Domain string `json:"domain,omitempty"`
	} `json:"site,omitempty"`
	Imp []struct {
		Ext struct {
			Bidder openrtb_ext.ImpExtSeedtag `json:"bidder"`
		} `json:"ext"`
	} `json:"imp,omitempty"`
}

// Builder builds a new instance of the Seedtag adapter for the given bidder with the given config.
func Builder(_ openrtb_ext.BidderName, config config.Adapter, server config.Server) (adapters.Bidder, error) {
	bidder := &adapter{
		endpoint: config.Endpoint,
	}
	return bidder, nil
}

// MakeRequests makes outgoing HTTP requests to Seedtag endpoint.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, reqInfo *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {

	var errors []error
	imps := make([]openrtb2.Imp, 0, len(request.Imp))

	for _, imp := range request.Imp {
		// Convert Floor into USD
		if imp.BidFloor > 0 && imp.BidFloorCur != "" && strings.ToUpper(imp.BidFloorCur) != "USD" {
			convertedValue, err := reqInfo.ConvertCurrency(imp.BidFloor, imp.BidFloorCur, "USD")
			if err != nil {
				errors = append(errors, err)
				continue
			}

			imp.BidFloorCur = "USD"
			imp.BidFloor = convertedValue
		}

		imps = append(imps, imp)
	}

	if len(imps) < 1 {
		return nil, errors
	}

	requestCopy := *request
	// Set the CUR of bid to USD after converting all floors
	requestCopy.Cur = []string{"USD"}
	requestCopy.Imp = imps
	requestJSON, err := jsonutil.Marshal(requestCopy)
	if err != nil {
		return nil, []error{err}
	}

	headers := http.Header{}
	headers.Add("Content-Type", "application/json;charset=utf-8")
	headers.Add("Accept", "application/json")

	requestData := &adapters.RequestData{
		Method:  http.MethodPost,
		Uri:     a.endpoint,
		Body:    requestJSON,
		Headers: headers,
		ImpIDs:  openrtb_ext.GetImpIDs(requestCopy.Imp),
	}

	return []*adapters.RequestData{requestData}, errors
}

// MakeBids unpacks the server's response into Bids.
func (a *adapter) MakeBids(request *openrtb2.BidRequest, requestData *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(responseData) {
		return nil, nil
	}

	err := adapters.CheckResponseStatusCodeForErrors(responseData)
	if err != nil {
		return nil, []error{err}
	}

	var response openrtb2.BidResponse
	if err := jsonutil.Unmarshal(responseData.Body, &response); err != nil {
		return nil, []error{err}
	}

	bidResponse := adapters.NewBidderResponseWithBidsCapacity(len(requestData.ImpIDs))

	var errs []error

	for _, seatBid := range response.SeatBid {
		for i := range seatBid.Bid {
			bid := &seatBid.Bid[i]

			bidType, err := getMediaTypeForBid(*bid)
			if err != nil {
				errs = append(errs, err)
				continue
			}

			bidResponse.Bids = append(bidResponse.Bids, &adapters.TypedBid{
				Bid:     bid,
				BidType: bidType,
			})
		}
	}

	return bidResponse, errs
}

// MakeTimeoutNotification reports a timed-out bid request to Seedtag.
// The URL matches the Prebid.js timeout pixel. Query params are read from the
// outgoing OpenRTB body: publisher token, inventory (bundle or domain), tid and tmax.
func (a *adapter) MakeTimeoutNotification(req *adapters.RequestData) (*adapters.RequestData, error) {
	if req == nil || len(req.Body) == 0 {
		return &adapters.RequestData{}, errors.New("seedtag timeout notification: empty request")
	}

	var bid timeoutBidRequest
	if err := jsonutil.Unmarshal(req.Body, &bid); err != nil {
		return &adapters.RequestData{}, err
	}

	query := url.Values{}
	query.Set("source", "PrebidServer")
	if publisherToken := firstNonEmpty(bid, func(params openrtb_ext.ImpExtSeedtag) string {
		return params.PublisherID
	}); publisherToken != "" {
		query.Set("publisherToken", publisherToken)
	}
	if bid.App != nil && bid.App.Bundle != "" {
		query.Set("bundle", bid.App.Bundle)
	}
	if bid.Site != nil && bid.Site.Domain != "" {
		query.Set("domain", bid.Site.Domain)
	}
	if adUnitID := firstNonEmpty(bid, func(params openrtb_ext.ImpExtSeedtag) string {
		return params.AdUnitID
	}); adUnitID != "" {
		query.Set("adUnitId", adUnitID)
	}
	if bid.Source.TID != "" {
		query.Set("tid", bid.Source.TID)
	}
	if bid.TMax > 0 {
		query.Set("timeout", strconv.FormatInt(bid.TMax, 10))
	}

	notificationURL, err := url.Parse(timeoutNotificationEndpoint)
	if err != nil {
		return &adapters.RequestData{}, err
	}
	notificationURL.RawQuery = query.Encode()

	return &adapters.RequestData{
		Method: http.MethodGet,
		Uri:    notificationURL.String(),
	}, nil
}

func firstNonEmpty(bid timeoutBidRequest, value func(openrtb_ext.ImpExtSeedtag) string) string {
	for _, imp := range bid.Imp {
		if found := value(imp.Ext.Bidder); found != "" {
			return found
		}
	}
	return ""
}

func getMediaTypeForBid(bid openrtb2.Bid) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case 1:
		return openrtb_ext.BidTypeBanner, nil
	case 2:
		return openrtb_ext.BidTypeVideo, nil
	default:
		return "", errors.New("bid.MType invalid")
	}

}
