package amlimedia

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

const bidderCurrency = "USD"

type adapter struct {
	endpoint string
}

// Builder builds a new Amli Media bidder for the given config.
func Builder(_ openrtb_ext.BidderName, cfg config.Adapter, _ config.Server) (adapters.Bidder, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("amlimedia: endpoint is required")
	}
	if _, err := url.Parse(endpoint); err != nil {
		return nil, fmt.Errorf("amlimedia: invalid endpoint: %w", err)
	}
	return &adapter{endpoint: endpoint}, nil
}

// MakeRequests builds one OpenRTB POST per impression. The exchange auctions a
// single imp, matching the Prebid.js adapter's one-ad-unit-per-request model.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, reqInfo *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	if len(request.Imp) == 0 {
		return nil, nil
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json;charset=utf-8")
	headers.Set("Accept", "application/json")

	var (
		out  []*adapters.RequestData
		errs []error
	)

	for i := range request.Imp {
		imp := request.Imp[i]
		params, err := parseBidderParams(&imp)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		imp.TagID = params.pid
		if err := applyFloor(&imp, params, reqInfo); err != nil {
			errs = append(errs, err)
			continue
		}

		reqCopy := *request
		reqCopy.Imp = []openrtb2.Imp{imp}
		if params.test != nil && *params.test == 1 {
			test := int8(1)
			reqCopy.Test = test
		}
		reqCopy.Cur = []string{bidderCurrency}

		body, err := jsonutil.Marshal(&reqCopy)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		out = append(out, &adapters.RequestData{
			Method:  "POST",
			Uri:     endpointFor(a.endpoint, params.pid),
			Body:    body,
			Headers: headers.Clone(),
			ImpIDs:  openrtb_ext.GetImpIDs(reqCopy.Imp),
		})
	}

	return out, errs
}

// MakeBids maps an Amli Media OpenRTB response into typed PBS bids.
func (a *adapter) MakeBids(internalRequest *openrtb2.BidRequest, _ *adapters.RequestData, response *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(response) {
		return nil, nil
	}
	if err := adapters.CheckResponseStatusCodeForErrors(response); err != nil {
		return nil, []error{err}
	}

	var bidResp openrtb2.BidResponse
	if err := jsonutil.Unmarshal(response.Body, &bidResp); err != nil {
		return nil, []error{&errortypes.BadServerResponse{
			Message: "amlimedia: failed to parse bid response: " + err.Error(),
		}}
	}

	bidderResponse := adapters.NewBidderResponseWithBidsCapacity(len(internalRequest.Imp))
	if bidResp.Cur != "" {
		bidderResponse.Currency = bidResp.Cur
	} else {
		bidderResponse.Currency = bidderCurrency
	}

	var errs []error
	for _, seatBid := range bidResp.SeatBid {
		for i := range seatBid.Bid {
			bid := seatBid.Bid[i]
			if bid.AdM == "" && bid.NURL == "" {
				errs = append(errs, &errortypes.BadServerResponse{
					Message: fmt.Sprintf("amlimedia: bid %q has neither adm nor nurl", bid.ID),
				})
				continue
			}
			bidType, err := resolveBidType(bid, internalRequest.Imp)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			bidderResponse.Bids = append(bidderResponse.Bids, &adapters.TypedBid{
				Bid:     &bid,
				BidType: bidType,
			})
		}
	}
	return bidderResponse, errs
}

type parsedParams struct {
	pid      string
	test     *int
	bidFloor *float64
}

type bidderExt struct {
	Bidder openrtb_ext.ImpExtAmlimedia `json:"bidder"`
}

func parseBidderParams(imp *openrtb2.Imp) (*parsedParams, error) {
	var ext bidderExt
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return nil, &errortypes.BadInput{Message: "amlimedia: invalid imp.ext: " + err.Error()}
	}
	pid, err := stringifyPID(ext.Bidder.PID)
	if err != nil {
		return nil, err
	}
	return &parsedParams{
		pid:      pid,
		test:     ext.Bidder.Test,
		bidFloor: ext.Bidder.BidFloor,
	}, nil
}

func stringifyPID(raw any) (string, error) {
	switch v := raw.(type) {
	case nil:
		return "", &errortypes.BadInput{Message: "amlimedia: pid is required"}
	case string:
		pid := strings.TrimSpace(v)
		if pid == "" {
			return "", &errortypes.BadInput{Message: "amlimedia: pid is required"}
		}
		return pid, nil
	case float64:
		// JSON numbers decode as float64.
		if v != float64(int64(v)) {
			return strconv.FormatFloat(v, 'f', -1, 64), nil
		}
		return strconv.FormatInt(int64(v), 10), nil
	default:
		pid := strings.TrimSpace(fmt.Sprint(v))
		if pid == "" || pid == "<nil>" {
			return "", &errortypes.BadInput{Message: "amlimedia: pid is required"}
		}
		return pid, nil
	}
}

func applyFloor(imp *openrtb2.Imp, params *parsedParams, reqInfo *adapters.ExtraRequestInfo) error {
	if imp.BidFloor <= 0 && params.bidFloor != nil && *params.bidFloor >= 0 {
		imp.BidFloor = *params.bidFloor
		imp.BidFloorCur = bidderCurrency
	}
	if imp.BidFloor <= 0 {
		return nil
	}
	cur := strings.ToUpper(strings.TrimSpace(imp.BidFloorCur))
	if cur == "" {
		imp.BidFloorCur = bidderCurrency
		return nil
	}
	if cur == bidderCurrency {
		imp.BidFloorCur = bidderCurrency
		return nil
	}
	if reqInfo == nil {
		imp.BidFloor = 0
		imp.BidFloorCur = ""
		return nil
	}
	converted, err := reqInfo.ConvertCurrency(imp.BidFloor, cur, bidderCurrency)
	if err != nil {
		// Match Prebid.js: drop an unconvertible floor rather than send a non-USD value.
		imp.BidFloor = 0
		imp.BidFloorCur = ""
		return nil
	}
	imp.BidFloor = converted
	imp.BidFloorCur = bidderCurrency
	return nil
}

func endpointFor(base, pid string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base + "&pid=" + url.QueryEscape(pid)
	}
	q := u.Query()
	q.Set("pid", pid)
	if q.Get("intg") == "" {
		q.Set("intg", "pbs")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func resolveBidType(bid openrtb2.Bid, imps []openrtb2.Imp) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupAudio:
		return openrtb_ext.BidTypeAudio, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	}
	for _, imp := range imps {
		if imp.ID != bid.ImpID {
			continue
		}
		if imp.Banner != nil {
			return openrtb_ext.BidTypeBanner, nil
		}
		if imp.Video != nil {
			return openrtb_ext.BidTypeVideo, nil
		}
		if imp.Audio != nil {
			return openrtb_ext.BidTypeAudio, nil
		}
		if imp.Native != nil {
			return openrtb_ext.BidTypeNative, nil
		}
	}
	return "", &errortypes.BadServerResponse{
		Message: fmt.Sprintf("amlimedia: unable to determine media type for imp %q", bid.ImpID),
	}
}
