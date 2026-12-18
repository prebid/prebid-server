package casai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/template"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/macros"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/iterutil"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

// bidderCurrency is the only currency the CAS.AI exchange trades in.
const bidderCurrency = "USD"

type adapter struct {
	endpoint *template.Template
}

// Builder builds a new instance of the CAS.AI adapter for the given bidder with the given config.
func Builder(bidderName openrtb_ext.BidderName, config config.Adapter, server config.Server) (adapters.Bidder, error) {
	endpoint, err := template.New("endpointTemplate").Parse(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to parse endpoint url template: %w", err)
	}

	return &adapter{endpoint: endpoint}, nil
}

// MakeRequests sends one request per impression and media type: the CAS.AI exchange runs an auction
// for a single impression of a single media type.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, requestInfo *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	var errs []error
	requests := make([]*adapters.RequestData, 0, len(request.Imp))

	for _, imp := range request.Imp {
		params, ext, err := parseImpExt(&imp)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		imp.Ext = ext

		if err := convertBidFloor(&imp, requestInfo); err != nil {
			errs = append(errs, err)
			continue
		}

		uri, err := a.buildEndpointURL(params)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		for _, singleFormatImp := range splitByMediaType(imp) {
			requestData, err := makeRequest(*request, singleFormatImp, uri)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			requests = append(requests, requestData)
		}
	}

	return requests, errs
}

// parseImpExt returns the bidder params and imp.ext without them. The other imp.ext fields,
// such as gpid and skadn, are kept.
func parseImpExt(imp *openrtb2.Imp) (*openrtb_ext.ExtImpCasai, json.RawMessage, error) {
	var ext map[string]json.RawMessage
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return nil, nil, &errortypes.BadInput{
			Message: fmt.Sprintf("imp %s: unable to parse imp.ext: %s", imp.ID, err.Error()),
		}
	}

	var params openrtb_ext.ExtImpCasai
	if err := jsonutil.Unmarshal(ext["bidder"], &params); err != nil {
		return nil, nil, &errortypes.BadInput{
			Message: fmt.Sprintf("imp %s: unable to parse imp.ext.bidder: %s", imp.ID, err.Error()),
		}
	}

	delete(ext, "bidder")
	if len(ext) == 0 {
		return &params, nil, nil
	}

	outgoingExt, err := jsonutil.Marshal(ext)
	if err != nil {
		return nil, nil, err
	}
	return &params, outgoingExt, nil
}

func convertBidFloor(imp *openrtb2.Imp, requestInfo *adapters.ExtraRequestInfo) error {
	if imp.BidFloor <= 0 || imp.BidFloorCur == "" || strings.EqualFold(imp.BidFloorCur, bidderCurrency) {
		return nil
	}

	bidFloor, err := requestInfo.ConvertCurrency(imp.BidFloor, imp.BidFloorCur, bidderCurrency)
	if err != nil {
		return &errortypes.BadInput{
			Message: fmt.Sprintf("imp %s: unable to convert bidfloor from %s to %s: %s", imp.ID, imp.BidFloorCur, bidderCurrency, err.Error()),
		}
	}

	imp.BidFloor = bidFloor
	imp.BidFloorCur = bidderCurrency
	return nil
}

func (a *adapter) buildEndpointURL(params *openrtb_ext.ExtImpCasai) (string, error) {
	return macros.ResolveMacros(a.endpoint, macros.EndpointTemplateParams{
		SupplyId: url.QueryEscape(params.SupplyID),
		Region:   url.QueryEscape(params.Region),
	})
}

// splitByMediaType returns one copy of the impression for each of its media types.
func splitByMediaType(imp openrtb2.Imp) []openrtb2.Imp {
	base := imp
	base.Banner, base.Video, base.Audio, base.Native = nil, nil, nil, nil

	var imps []openrtb2.Imp
	if imp.Banner != nil {
		bannerImp := base
		bannerImp.Banner = imp.Banner
		imps = append(imps, bannerImp)
	}
	if imp.Video != nil {
		videoImp := base
		videoImp.Video = imp.Video
		imps = append(imps, videoImp)
	}
	if imp.Native != nil {
		nativeImp := base
		nativeImp.Native = imp.Native
		imps = append(imps, nativeImp)
	}
	return imps
}

func makeRequest(request openrtb2.BidRequest, imp openrtb2.Imp, uri string) (*adapters.RequestData, error) {
	request.Imp = []openrtb2.Imp{imp}
	request.Cur = []string{bidderCurrency}

	body, err := jsonutil.Marshal(request)
	if err != nil {
		return nil, err
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json;charset=utf-8")
	headers.Set("Accept", "application/json")

	return &adapters.RequestData{
		Method:  http.MethodPost,
		Uri:     uri,
		Body:    body,
		Headers: headers,
		ImpIDs:  openrtb_ext.GetImpIDs(request.Imp),
	}, nil
}

// MakeBids converts the CAS.AI response into Prebid Server bids.
func (a *adapter) MakeBids(request *openrtb2.BidRequest, requestData *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(responseData) {
		return nil, nil
	}

	if err := adapters.CheckResponseStatusCodeForErrors(responseData); err != nil {
		return nil, []error{err}
	}

	var response openrtb2.BidResponse
	if err := jsonutil.Unmarshal(responseData.Body, &response); err != nil {
		return nil, []error{&errortypes.BadServerResponse{
			Message: fmt.Sprintf("unable to parse bid response: %s", err.Error()),
		}}
	}

	var sentRequest openrtb2.BidRequest
	if err := jsonutil.Unmarshal(requestData.Body, &sentRequest); err != nil {
		return nil, []error{err}
	}

	bidderResponse := adapters.NewBidderResponseWithBidsCapacity(1)
	if response.Cur != "" {
		bidderResponse.Currency = response.Cur
	}

	var errs []error
	for seatBid := range iterutil.SlicePointerValues(response.SeatBid) {
		for bid := range iterutil.SlicePointerValues(seatBid.Bid) {
			bidType, err := getBidType(bid, sentRequest.Imp)
			if err != nil {
				errs = append(errs, err)
				continue
			}

			resolvePriceMacro(bid)
			bidderResponse.Bids = append(bidderResponse.Bids, &adapters.TypedBid{
				Bid:     bid,
				BidType: bidType,
			})
		}
	}

	return bidderResponse, errs
}

// getBidType reads the media type from bid.mtype. A response without it gets the media type of the
// impression in the sent request, which always has exactly one.
func getBidType(bid *openrtb2.Bid, sentImps []openrtb2.Imp) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	case 0:
		return getSentMediaType(bid, sentImps)
	default:
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("unsupported mtype %d for impression %s", bid.MType, bid.ImpID),
		}
	}
}

func getSentMediaType(bid *openrtb2.Bid, sentImps []openrtb2.Imp) (openrtb_ext.BidType, error) {
	for imp := range iterutil.SlicePointerValues(sentImps) {
		if imp.ID != bid.ImpID {
			continue
		}
		switch {
		case imp.Banner != nil:
			return openrtb_ext.BidTypeBanner, nil
		case imp.Video != nil:
			return openrtb_ext.BidTypeVideo, nil
		case imp.Native != nil:
			return openrtb_ext.BidTypeNative, nil
		}
	}

	return "", &errortypes.BadServerResponse{
		Message: fmt.Sprintf("unable to find the media type of the bid for impression %s", bid.ImpID),
	}
}

// resolvePriceMacro fills ${AUCTION_PRICE}, raw and URL-encoded, with the bid price. The CAS.AI
// impression trackers in the markup read the clearing price from it.
func resolvePriceMacro(bid *openrtb2.Bid) {
	price := strconv.FormatFloat(bid.Price, 'f', -1, 64)
	replacer := strings.NewReplacer(
		"${AUCTION_PRICE}", price,
		"%24%7BAUCTION_PRICE%7D", price,
	)

	bid.AdM = replacer.Replace(bid.AdM)
	bid.NURL = replacer.Replace(bid.NURL)
	bid.BURL = replacer.Replace(bid.BURL)
}
