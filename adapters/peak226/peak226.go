package peak226

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"text/template"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/macros"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

const (
	defaultRegion = "us"
	currencyUSD   = "USD"
	// zeroIFA is the sentinel value the OS reports for device.ifa when the user has not
	// granted app tracking permission (e.g. iOS ATT declined). It is not a real device ID.
	zeroIFA = "00000000-0000-0000-0000-000000000000"
)

type adapter struct {
	endpoint *template.Template
}

// peak226Bid extends openrtb2.Bid with the non-standard adm_native field.
type peak226Bid struct {
	openrtb2.Bid
	AdmNative json.RawMessage `json:"adm_native,omitempty"`
}

type peak226SeatBid struct {
	Bid []peak226Bid `json:"bid"`
}

type peak226Response struct {
	Cur     string           `json:"cur"`
	SeatBid []peak226SeatBid `json:"seatbid"`
}

// Builder builds a new instance of the Peak226 adapter for the given bidder with the given config.
func Builder(bidderName openrtb_ext.BidderName, config config.Adapter, server config.Server) (adapters.Bidder, error) {
	endpointTemplate, err := template.New("endpointTemplate").Parse(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to parse endpoint url template: %v", err)
	}

	bidder := &adapter{
		endpoint: endpointTemplate,
	}
	return bidder, nil
}

// regionPublisher groups impressions by both region and publisher ID, since each is a
// distinct request-level value (endpoint region, site/app.publisher.id) and impressions
// with different publisherId values must not be merged into the same outgoing request.
type regionPublisher struct {
	region      string
	publisherID string
}

func (a *adapter) MakeRequests(request *openrtb2.BidRequest, reqInfo *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	var errs []error

	impGroups := make(map[regionPublisher][]openrtb2.Imp)
	var groupOrder []regionPublisher

	for _, imp := range request.Imp {
		var bidderExt adapters.ExtImpBidder
		if err := jsonutil.Unmarshal(imp.Ext, &bidderExt); err != nil {
			errs = append(errs, &errortypes.BadInput{
				Message: fmt.Sprintf("imp #%s: %s", imp.ID, err.Error()),
			})
			continue
		}

		var peak226Ext openrtb_ext.ImpExtPeak226
		if err := jsonutil.Unmarshal(bidderExt.Bidder, &peak226Ext); err != nil {
			errs = append(errs, &errortypes.BadInput{
				Message: fmt.Sprintf("imp #%s: %s", imp.ID, err.Error()),
			})
			continue
		}

		imp.TagID = peak226Ext.PlacementID

		if err := stripBidderExt(&imp); err != nil {
			errs = append(errs, &errortypes.BadInput{
				Message: fmt.Sprintf("imp #%s: %s", imp.ID, err.Error()),
			})
			continue
		}

		if imp.BidFloor > 0 && imp.BidFloorCur != "" && !strings.EqualFold(imp.BidFloorCur, currencyUSD) {
			convertedValue, err := reqInfo.ConvertCurrency(imp.BidFloor, imp.BidFloorCur, currencyUSD)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			imp.BidFloor = convertedValue
			imp.BidFloorCur = currencyUSD
		}

		if imp.BidFloor > 0 && imp.BidFloorCur == "" {
			imp.BidFloorCur = currencyUSD
		}

		region := peak226Ext.Region
		if region == "" {
			region = defaultRegion
		}

		key := regionPublisher{region: region, publisherID: peak226Ext.PublisherID}
		if _, ok := impGroups[key]; !ok {
			groupOrder = append(groupOrder, key)
		}
		impGroups[key] = append(impGroups[key], imp)
	}

	if len(groupOrder) == 0 {
		return nil, errs
	}

	device := sanitizeDevice(request.Device)
	requests := make([]*adapters.RequestData, 0, len(groupOrder))

	for _, key := range groupOrder {
		imps := impGroups[key]

		requestCopy := *request
		requestCopy.Imp = imps
		requestCopy.Device = device
		setPublisherID(&requestCopy, key.publisherID)
		if err := setSSP(&requestCopy, key.publisherID); err != nil {
			errs = append(errs, err)
			continue
		}

		endpoint, err := macros.ResolveMacros(a.endpoint, macros.EndpointTemplateParams{Region: key.region})
		if err != nil {
			errs = append(errs, err)
			continue
		}

		requestJSON, err := jsonutil.Marshal(&requestCopy)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		headers := http.Header{}
		headers.Add("Content-Type", "application/json;charset=utf-8")
		headers.Add("Accept", "application/json")

		requests = append(requests, &adapters.RequestData{
			Method:  http.MethodPost,
			Uri:     endpoint,
			Body:    requestJSON,
			Headers: headers,
			ImpIDs:  openrtb_ext.GetImpIDs(requestCopy.Imp),
		})
	}

	if len(requests) == 0 {
		return nil, errs
	}

	return requests, errs
}

// stripBidderExt removes only the "bidder" key from imp.ext, preserving non-bidder
// signals such as gpid, data and tid that the Prebid.js adapter also forwards. When
// nothing else remains, imp.Ext is cleared so the imp serializes without an empty "ext".
func stripBidderExt(imp *openrtb2.Imp) error {
	if len(imp.Ext) == 0 {
		imp.Ext = nil
		return nil
	}

	var ext map[string]json.RawMessage
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return err
	}

	delete(ext, "bidder")

	if len(ext) == 0 {
		imp.Ext = nil
		return nil
	}

	updatedExt, err := jsonutil.Marshal(ext)
	if err != nil {
		return err
	}
	imp.Ext = updatedExt

	return nil
}

// setPublisherID mirrors the Prebid.js adapter's behavior of writing the publisherId
// param onto app.publisher.id when the request is an app request, or site.publisher.id otherwise.
func setPublisherID(request *openrtb2.BidRequest, publisherID string) {
	if publisherID == "" {
		return
	}

	if request.App != nil {
		appCopy := *request.App
		appCopy.Publisher = clonePublisher(appCopy.Publisher, publisherID)
		request.App = &appCopy
		return
	}

	if request.Site != nil {
		siteCopy := *request.Site
		siteCopy.Publisher = clonePublisher(siteCopy.Publisher, publisherID)
		request.Site = &siteCopy
	}
}

// setSSP writes the publisher ID to request.ext.ssp, keeping any other request.ext keys.
func setSSP(request *openrtb2.BidRequest, publisherID string) error {
	if publisherID == "" {
		return nil
	}

	var ext map[string]json.RawMessage
	if len(request.Ext) > 0 {
		if err := jsonutil.Unmarshal(request.Ext, &ext); err != nil {
			return &errortypes.BadInput{Message: fmt.Sprintf("invalid request.ext: %s", err.Error())}
		}
	}
	// a JSON null ext unmarshals to a nil map
	if ext == nil {
		ext = map[string]json.RawMessage{}
	}

	ssp, err := jsonutil.Marshal(publisherID)
	if err != nil {
		return err
	}
	ext["ssp"] = ssp

	updatedExt, err := jsonutil.Marshal(ext)
	if err != nil {
		return err
	}
	request.Ext = updatedExt

	return nil
}

// sanitizeDevice clears device.ifa when it's the all-zero sentinel value reported by the
// OS when app tracking permission was declined, so it's never forwarded as if it were a
// real device ID. There is no cookie-sync equivalent for app traffic; device.ifa and
// user.eids (from an in-app ID SDK, if the app integrates one) are the identity signals
// available for app-originated requests, and both already pass through unmodified otherwise.
func sanitizeDevice(device *openrtb2.Device) *openrtb2.Device {
	if device == nil || device.IFA != zeroIFA {
		return device
	}
	deviceCopy := *device
	deviceCopy.IFA = ""
	return &deviceCopy
}

func clonePublisher(publisher *openrtb2.Publisher, id string) *openrtb2.Publisher {
	if publisher == nil {
		return &openrtb2.Publisher{ID: id}
	}
	publisherCopy := *publisher
	publisherCopy.ID = id
	return &publisherCopy
}

func (a *adapter) MakeBids(request *openrtb2.BidRequest, requestData *adapters.RequestData, response *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(response) {
		return nil, nil
	}

	if err := adapters.CheckResponseStatusCodeForErrors(response); err != nil {
		return nil, []error{err}
	}

	var bidResp peak226Response
	if err := jsonutil.Unmarshal(response.Body, &bidResp); err != nil {
		return nil, []error{&errortypes.BadServerResponse{
			Message: fmt.Sprintf("bad server response: %s", err.Error()),
		}}
	}

	totalBids := 0
	for _, seatBid := range bidResp.SeatBid {
		totalBids += len(seatBid.Bid)
	}

	bidderResponse := adapters.NewBidderResponseWithBidsCapacity(totalBids)
	if bidResp.Cur != "" {
		bidderResponse.Currency = bidResp.Cur
	}

	var errs []error
	for _, seatBid := range bidResp.SeatBid {
		for _, peakBid := range seatBid.Bid {
			bid := peakBid.Bid

			bidType, err := getMediaTypeForBid(bid)
			if err != nil {
				errs = append(errs, err)
				continue
			}

			// peak226 native responses sometimes carry markup in a non-standard adm_native
			// field (an already-parsed ORTB native object) instead of adm (a JSON string per
			// OpenRTB), with adm left empty.
			if bid.AdM == "" && len(peakBid.AdmNative) > 0 {
				bid.AdM = string(peakBid.AdmNative)
			}
			resolveMacros(&bid)

			bidderResponse.Bids = append(bidderResponse.Bids, &adapters.TypedBid{
				Bid:     &bid,
				BidType: bidType,
			})
		}
	}

	return bidderResponse, errs
}

// resolveMacros substitutes the OpenRTB ${AUCTION_PRICE} macro in adm, nurl and burl with
// the bid price. peak226 always returns the macro in adm and relies on the demand-side
// adapter to expand it, so leaving it unresolved would render the literal macro text in the
// creative and report the wrong price on the win and billing notices.
//
// A plain substring replace is enough for native adm (recovered from adm_native) since it is
// opaque JSON text and the macro only ever appears inside a string value (observed so far in
// a nested tracker URL), never in JSON structural syntax.
func resolveMacros(bid *openrtb2.Bid) {
	if bid == nil {
		return
	}
	price := strconv.FormatFloat(bid.Price, 'f', -1, 64)
	bid.AdM = strings.Replace(bid.AdM, "${AUCTION_PRICE}", price, -1)
	bid.NURL = strings.Replace(bid.NURL, "${AUCTION_PRICE}", price, -1)
	bid.BURL = strings.Replace(bid.BURL, "${AUCTION_PRICE}", price, -1)
}

func getMediaTypeForBid(bid openrtb2.Bid) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	}

	return "", &errortypes.BadServerResponse{
		Message: fmt.Sprintf("unrecognized bid type for impression %s", bid.ImpID),
	}
}
