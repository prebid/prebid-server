package resetdigital

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"text/template"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/macros"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"golang.org/x/text/currency"
)

const (
	contentTypeJSON = "application/json"
	openRTBVersion  = "2.6"
	currencyUSD     = "USD"
	bidderSeat      = "resetdigital"
)

var baseHeaders = http.Header{
	"Content-Type":      []string{contentTypeJSON},
	"Accept":            []string{contentTypeJSON},
	"X-OpenRTB-Version": []string{openRTBVersion},
}

type adapter struct {
	endpoint *template.Template
}

func Builder(_ openrtb_ext.BidderName, cfg config.Adapter, _ config.Server) (adapters.Bidder, error) {
	endpointTemplate, err := template.New("endpointTemplate").Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to parse endpoint url template: %v", err)
	}

	return &adapter{
		endpoint: endpointTemplate,
	}, nil
}

func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {

	if len(request.Imp) != 1 {
		return nil, []error{&errortypes.BadInput{
			Message: "ResetDigital adapter supports only one impression per request",
		}}
	}

	imp := request.Imp[0]
	var bidderExt adapters.ExtImpBidder
	if err := json.Unmarshal(imp.Ext, &bidderExt); err != nil {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Error parsing bidderExt from imp.ext: %v", err),
		}}
	}

	var resetDigitalExt openrtb_ext.ImpExtResetDigital
	if err := json.Unmarshal(bidderExt.Bidder, &resetDigitalExt); err != nil {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Error parsing resetDigitalExt from bidderExt.bidder: %v", err),
		}}
	}

	reqCopy := openrtb2.BidRequest{
		ID:     request.ID,
		Source: request.Source,
		TMax:   request.TMax,
		Test:   request.Test,
		Imp:    []openrtb2.Imp{imp},
		Device: request.Device,
		Site:   request.Site,
		App:    request.App,
		User:   request.User,
		Regs:   request.Regs,
		Ext:    request.Ext,
		AT:     request.AT,
		BAdv:   request.BAdv,
		BCat:   request.BCat,
		BSeat:  request.BSeat,
		WLang:  request.WLang,
		WSeat:  request.WSeat,
	}

	if imp.TagID == "" {
		reqCopy.Imp[0].TagID = getTagID(resetDigitalExt)
	}

	reqCopy.Cur = validateAndFilterCurrencies(request.Cur)

	reqBody, err := json.Marshal(&reqCopy)
	if err != nil {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Error marshalling OpenRTB request: %v", err),
		}}
	}

	uri, err := macros.ResolveMacros(a.endpoint, macros.EndpointTemplateParams{
		PublisherID: url.PathEscape(getPubID(resetDigitalExt)),
	})
	if err != nil {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Failed to build endpoint URL: %v", err),
		}}
	}

	reqHeaders := baseHeaders.Clone()

	reqs := []*adapters.RequestData{
		{
			Method:  http.MethodPost,
			Uri:     uri,
			Body:    reqBody,
			Headers: reqHeaders,
			ImpIDs:  []string{imp.ID},
		},
	}

	return reqs, nil
}

func (a *adapter) MakeBids(request *openrtb2.BidRequest, _ *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if responseData.StatusCode == http.StatusNoContent {
		return nil, nil
	}

	if responseData.StatusCode >= http.StatusBadRequest && responseData.StatusCode < http.StatusInternalServerError {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Unexpected status code: %d. Run with request.debug = 1 for more info", responseData.StatusCode),
		}}
	}

	if responseData.StatusCode != http.StatusOK {
		return nil, []error{&errortypes.BadServerResponse{
			Message: fmt.Sprintf("Unexpected status code: %d. Run with request.debug = 1 for more info", responseData.StatusCode),
		}}
	}

	var bidResp openrtb2.BidResponse
	if err := json.Unmarshal(responseData.Body, &bidResp); err != nil {
		return nil, []error{&errortypes.BadServerResponse{
			Message: fmt.Sprintf("Bad server response: %s", err),
		}}
	}

	if len(bidResp.SeatBid) == 0 {
		return nil, nil
	}

	return parseBidResponse(request, &bidResp)
}

func parseBidResponse(request *openrtb2.BidRequest, bidResp *openrtb2.BidResponse) (*adapters.BidderResponse, []error) {
	bidResponse := adapters.NewBidderResponseWithBidsCapacity(len(bidResp.SeatBid))
	var errs []error

	if bidResp.Cur != "" {
		bidResponse.Currency = bidResp.Cur
	} else {
		cur := validateAndFilterCurrencies(request.Cur)
		bidResponse.Currency = cur[0]
	}

	for _, seatBid := range bidResp.SeatBid {
		for i := range seatBid.Bid {
			if seatBid.Bid[i].Price <= 0 {
				errs = append(errs, &errortypes.Warning{
					Message: fmt.Sprintf("price %f <= 0 filtered out", seatBid.Bid[i].Price),
				})
				continue
			}

			bidType, err := getBidType(seatBid.Bid[i], request)
			if err != nil {
				errs = append(errs, err)
				continue
			}

			seat := openrtb_ext.BidderName(bidderSeat)
			if seatBid.Seat != "" {
				seat = openrtb_ext.BidderName(seatBid.Seat)
			}

			bidResponse.Bids = append(bidResponse.Bids, &adapters.TypedBid{
				Bid:     &seatBid.Bid[i],
				BidType: bidType,
				Seat:    seat,
			})
		}
	}

	return bidResponse, errs
}

// getPubID returns pubId, falling back to the deprecated placement_id param.
func getPubID(ext openrtb_ext.ImpExtResetDigital) string {
	if pubID := strings.TrimSpace(ext.PubID); pubID != "" {
		return pubID
	}
	return strings.TrimSpace(ext.PlacementID)
}

// getTagID returns placement_id when present, otherwise pubId.
func getTagID(ext openrtb_ext.ImpExtResetDigital) string {
	if ext.PlacementID != "" {
		return ext.PlacementID
	}
	return ext.PubID
}

func getBidType(bid openrtb2.Bid, request *openrtb2.BidRequest) (openrtb_ext.BidType, error) {
	if bid.MType > 0 {
		switch bid.MType {
		case openrtb2.MarkupBanner:
			return openrtb_ext.BidTypeBanner, nil
		case openrtb2.MarkupVideo:
			return openrtb_ext.BidTypeVideo, nil
		case openrtb2.MarkupAudio:
			return openrtb_ext.BidTypeAudio, nil
		default:
			return "", &errortypes.BadServerResponse{
				Message: fmt.Sprintf("Unsupported MType %d for impression %s", bid.MType, bid.ImpID),
			}
		}
	}
	if request.Imp[0].ID != bid.ImpID {
		return "", fmt.Errorf("no matching impression found for ImpID: %s", bid.ImpID)
	}
	return getMediaType(request.Imp[0]), nil
}

func validateAndFilterCurrencies(currencies []string) []string {
	valid := make([]string, 0, len(currencies))
	for _, s := range currencies {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		s = strings.ToUpper(s)
		if u, err := currency.ParseISO(s); err == nil {
			valid = append(valid, u.String())
		}
	}
	if len(valid) == 0 {
		return []string{currencyUSD}
	}
	return valid
}

func getMediaType(imp openrtb2.Imp) openrtb_ext.BidType {
	switch {
	case imp.Video != nil:
		return openrtb_ext.BidTypeVideo
	case imp.Audio != nil:
		return openrtb_ext.BidTypeAudio
	default:
		return openrtb_ext.BidTypeBanner
	}
}
