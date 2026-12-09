package openrtb2

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/config/util"
	"github.com/prebid/prebid-server/v4/logger"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
	jsonpatch "gopkg.in/evanphx/json-patch.v5"
)

// getMultiImpLogSampleRate is sampled because a misconfigured stored request would log on every request.
const getMultiImpLogSampleRate = 0.01

// enforceSingleImp keeps only the first imp, as the GET interface carries one impression,
// and logs a sample of the discards with referrer and account.
func enforceSingleImp(httpRequest *http.Request, requestJson []byte, accountID string) ([]byte, error) {
	if len(requestJson) == 0 {
		return requestJson, nil
	}

	var reqMap map[string]json.RawMessage
	if err := json.Unmarshal(requestJson, &reqMap); err != nil {
		return nil, err
	}

	impsRaw, hasImps := reqMap["imp"]
	if !hasImps {
		return requestJson, nil
	}

	var imps []json.RawMessage
	if err := json.Unmarshal(impsRaw, &imps); err != nil {
		return nil, err
	}

	if len(imps) <= 1 {
		return requestJson, nil
	}

	discarded := len(imps) - 1
	util.LogRandomSample(
		fmt.Sprintf(
			"GET /openrtb2/auction resolved to %d impressions; discarded %d after the first. referrer=%q account=%q",
			discarded+1, discarded, httpRequest.Referer(), accountID,
		),
		logger.Warnf,
		getMultiImpLogSampleRate,
	)

	trimmed, err := json.Marshal(imps[:1])
	if err != nil {
		return nil, err
	}
	reqMap["imp"] = trimmed
	return json.Marshal(reqMap)
}

// reUnfilledMacro matches any unexpanded GAM-style macro (%%anything%%) that appears anywhere
// inside a query param value. Such values are dropped before parsing so they never end up as
// literal strings in the bid request — for example curl=https://example.com/%%PATTERN:show%%.
var reUnfilledMacro = regexp.MustCompile(`%%[^%]+%%`)

// sanitizeGETQuery returns a copy of q with unfilled macro values dropped and
// control characters stripped from all remaining string values.
func sanitizeGETQuery(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for key, vals := range q {
		var cleaned []string
		for _, v := range vals {
			if reUnfilledMacro.MatchString(v) {
				continue
			}
			stripped := strings.Map(func(r rune) rune {
				if r < 0x20 || r == 0x7F {
					return -1
				}
				return r
			}, v)
			cleaned = append(cleaned, stripped)
		}
		if len(cleaned) > 0 {
			out[key] = cleaned
		}
	}
	return out
}

// getParams holds the parts of a GET request that can only be applied once the stored
// request is merged: the imp patches and the inventory fields.
type getParams struct {
	impPatch          json.RawMessage
	impIndexPatches   map[int]map[string]interface{} // per-imp patches from req.imp.N.xxx paths
	reqIndexedPatches []reqIndexedPatch              // req.xxx paths with numeric segments, applied after stored-request merge
	pubid             string
	page              string
	app               map[string]interface{} // app-level fields (bundle, name, domain, storeurl)
	content           map[string]interface{}
}

// reqIndexedPatch is a req.xxx path with an array index; it targets an array of the stored request.
type reqIndexedPatch struct {
	segs []string
	val  interface{}
}

func (p *getParams) hasInventory() bool {
	return p.pubid != "" || p.page != "" || len(p.app) > 0 || len(p.content) > 0
}

// detectContextKey returns the context object ("site", "app" or "dooh") declared in the
// merged request, or "" when there is none.
func detectContextKey(requestJson []byte) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(requestJson, &m) != nil {
		return ""
	}
	for _, key := range []string{"app", "dooh", "site"} {
		if _, ok := m[key]; ok {
			return key
		}
	}
	return ""
}

// applyInventory writes the inventory params (pubid, page, app params, content) into the
// context object of the merged request, so the result matches a POST body carrying the
// same fields. A declared context always wins; params meant for another context are
// dropped. Without a declared context, page selects site and app params select app; the
// remaining params go to site, the object setSiteImplicitly builds for such a POST.
func (p *getParams) applyInventory(requestJson []byte) ([]byte, error) {
	if !p.hasInventory() {
		return requestJson, nil
	}

	ctxKey := detectContextKey(requestJson)
	if ctxKey == "" {
		hasSite := p.page != ""
		hasApp := len(p.app) > 0
		switch {
		case hasSite && hasApp:
			return nil, fmt.Errorf("GET request specifies both site params (page) and app params (bundle/name/domain/storeurl); the stored request must declare the channel")
		case hasApp:
			ctxKey = "app"
		default:
			ctxKey = "site"
		}
	} else {
		if p.page != "" && ctxKey != "site" {
			logger.Warnf("GET page param ignored; request context is %s", ctxKey)
		}
		if len(p.app) > 0 && ctxKey != "app" {
			logger.Warnf("GET app params (bundle/name/domain/storeurl) ignored; request context is %s", ctxKey)
		}
	}

	ctxPatch := map[string]interface{}{}
	if p.pubid != "" {
		ctxPatch["publisher"] = map[string]interface{}{"id": p.pubid}
	}
	if p.page != "" && ctxKey == "site" {
		ctxPatch["page"] = p.page
	}
	if ctxKey == "app" {
		for k, v := range p.app {
			ctxPatch[k] = v
		}
	}
	if len(p.content) > 0 {
		ctxPatch["content"] = p.content
	}
	if len(ctxPatch) == 0 {
		return requestJson, nil
	}

	patchJSON, err := json.Marshal(map[string]interface{}{ctxKey: ctxPatch})
	if err != nil {
		return nil, err
	}
	return jsonpatch.MergePatch(requestJson, patchJSON)
}

// parseGETRequest builds the request JSON that is merged over the stored request named by
// srid. Values are written to sparse maps so an explicit zero, such as coppa=0, still
// overrides the stored value. Precedence, lowest first: stored request, req= blob,
// standard headers (User-Agent, X-Forwarded-For), named params, X-Device-* headers,
// req.xxx paths.
func parseGETRequest(r *http.Request, maxInitialLineLength int, maxObjectBytes int64) ([]byte, *getParams, error) {
	if maxInitialLineLength > 0 {
		if lineLength := len(r.Method) + 1 + len(r.URL.RequestURI()) + 1 + len(r.Proto); lineLength > maxInitialLineLength {
			return nil, nil, fmt.Errorf("request line exceeded max size of %d bytes", maxInitialLineLength)
		}
	}

	q := sanitizeGETQuery(r.URL.Query())

	srid := qFirst(q, "srid", "tag_id")
	if srid == "" {
		return nil, nil, fmt.Errorf("GET /openrtb2/auction requires 'srid' (stored request ID) query parameter")
	}

	if len(q) == 1 {
		reqMap := map[string]interface{}{
			"ext": map[string]interface{}{
				"prebid": map[string]interface{}{
					"storedrequest": map[string]interface{}{"id": srid},
					"server":        map[string]interface{}{"http_method": "GET"},
				},
			},
		}
		applyGETHeaderParamsToMap(r.Header, reqMap)
		var fastImpPatch json.RawMessage
		if player := strings.TrimSpace(r.Header.Get("X-Device-Player")); player != "" {
			p, perr := json.Marshal(map[string]interface{}{"displaymanager": player})
			if perr != nil {
				return nil, nil, perr
			}
			fastImpPatch = p
		}
		b, err := json.Marshal(reqMap)
		return b, &getParams{impPatch: fastImpPatch}, err
	}

	reqMap := map[string]interface{}{}

	if raw := qFirst(q, "req"); raw != "" {
		if maxObjectBytes > 0 && int64(len(raw)) > maxObjectBytes {
			return nil, nil, fmt.Errorf("req param exceeds max size of %d bytes", maxObjectBytes)
		}
		blob, err := parseReqParam(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("req: %w", err)
		}
		if err := unmarshalKeepingNumbers(blob, &reqMap); err != nil {
			return nil, nil, fmt.Errorf("req: %w", err)
		}
		stripDroppedKeys(reqMap)
	}

	reqW := newMapWriter(q, reqMap)

	prebidMap := map[string]interface{}{
		"storedrequest": map[string]interface{}{"id": srid},
		"server":        map[string]interface{}{"http_method": "GET"},
	}
	pm := newMapWriter(q, prebidMap)
	pm.text("of")
	pm.text("om")
	pm.flag("debug", true)
	reqW.flag("test", 1)
	reqW.intN("tmax", getDomainPositive)

	applyGETPrivacyParamsToMap(q, reqMap)

	appMap := map[string]interface{}{}
	aw := newMapWriter(q, appMap)
	aw.text("bundle", "app_bundle")
	aw.text("name", "appname", "app_name")
	aw.text("domain", "app_domain")
	aw.text("storeurl", "app_storeurl")

	gp := &getParams{
		pubid:   qFirst(q, "pubid", "account"),
		page:    qFirst(q, "page"),
		app:     appMap,
		content: buildGETContentMap(q),
	}

	reqW.csv("bcat")
	reqW.csv("badv")

	impPatch, err := buildImpOverrideFromGET(r.Header, q)
	if err != nil {
		return nil, nil, err
	}
	gp.impPatch = impPatch

	applyGETHeaderParamsToMap(r.Header, reqMap)

	extMap := subMap(reqMap, "ext")
	extPrebid := subMap(extMap, "prebid")
	mergeInto(extPrebid, prebidMap)
	extMap["prebid"] = extPrebid
	reqMap["ext"] = extMap

	impPatchMap := map[string]interface{}{}
	if len(gp.impPatch) > 0 {
		if err := json.Unmarshal(gp.impPatch, &impPatchMap); err != nil {
			return nil, nil, err
		}
	}
	if err := applyGETDottedPaths(q, reqMap, impPatchMap, gp, maxObjectBytes); err != nil {
		return nil, nil, err
	}
	if len(impPatchMap) > 0 {
		if gp.impPatch, err = json.Marshal(impPatchMap); err != nil {
			return nil, nil, err
		}
	}

	b, err := json.Marshal(reqMap)
	return b, gp, err
}

// applyGETPrivacyParamsToMap writes the privacy and device query params into reqMap.
func applyGETPrivacyParamsToMap(q url.Values, reqMap map[string]interface{}) {
	regsMap := map[string]interface{}{}
	rw := newMapWriter(q, regsMap)
	rw.intN("gdpr", getDomainInt8)
	if _, hasGDPR := regsMap["gdpr"]; !hasGDPR {
		if gdpr, ok := parseGDPRApplies(qFirst(q, "gdpr_applies")); ok {
			regsMap["gdpr"] = gdpr
		}
	}
	if gppSIDs := qCSV(q, "gpps", "gpp_sid"); len(gppSIDs) > 0 {
		var ids []int
		for _, s := range gppSIDs {
			if i := qParseInt(s); i > 0 {
				ids = append(ids, i)
			}
		}
		if len(ids) > 0 {
			regsMap["gpp_sid"] = ids
		}
	}
	rw.intN("coppa", getDomainInt8)
	if gpc, ok := qIntIn(q, getDomainNonNegative, "gpc"); ok {
		regsExt := subMap(regsMap, "ext")
		regsExt["gpc"] = strconv.Itoa(gpc)
		regsMap["ext"] = regsExt
	}

	tcfConsent := qFirst(q, "tcfc")
	usPrivacy := qFirst(q, "us_privacy", "usp")
	gpp := qFirst(q, "gpp", "gppc")
	// A generic consent string goes where consent_type says, as on the AMP endpoint:
	// 3 is CCPA, 4 is GPP, anything else is TCF. A dedicated param always wins.
	if consent := qFirst(q, "gdpr_consent", "consent_string", "cs"); consent != "" {
		switch qParseInt(qFirst(q, "consent_type", "cst")) {
		case 3:
			if usPrivacy == "" {
				usPrivacy = consent
			}
		case 4:
			if gpp == "" {
				gpp = consent
			}
		default:
			if tcfConsent == "" {
				tcfConsent = consent
			}
		}
	}
	if usPrivacy != "" {
		regsMap["us_privacy"] = usPrivacy
	}
	if gpp != "" {
		regsMap["gpp"] = gpp
	}
	if len(regsMap) > 0 {
		reqMap["regs"] = regsMap
	}

	if tcfConsent != "" {
		userMap := subMap(reqMap, "user")
		userMap["consent"] = tcfConsent
		reqMap["user"] = userMap
	}
	if addtlConsent := qFirst(q, "addtl_consent"); addtlConsent != "" {
		userMap := subMap(reqMap, "user")
		userExt := subMap(userMap, "ext")
		userExt["ConsentedProvidersSettings"] = map[string]interface{}{
			"consented_providers": addtlConsent,
		}
		userMap["ext"] = userExt
		reqMap["user"] = userMap
	}

	deviceMap := subMap(reqMap, "device")
	dw := newMapWriter(q, deviceMap)
	dw.intN("dnt", getDomainInt8)
	dw.intN("lmt", getDomainInt8)
	// Reject the all-zero UUID placeholder produced by unfilled query macros.
	if ifa := qFirst(q, "ifa"); ifa != "" && ifa != "00000000-0000-0000-0000-000000000000" {
		deviceMap["ifa"] = ifa
	}
	dw.text("ua")
	dw.intN("devicetype", getDomainInt8, "dtype")
	if ifaType := qFirst(q, "ifat"); ifaType != "" {
		devExt := subMap(deviceMap, "ext")
		devExt["ifa_type"] = ifaType
		deviceMap["ext"] = devExt
	}
	if parsed := net.ParseIP(strings.TrimSpace(qFirst(q, "ip"))); parsed != nil {
		if parsed.To4() != nil {
			deviceMap["ip"] = parsed.String()
		} else {
			deviceMap["ipv6"] = parsed.String()
		}
	}
	if parsed := net.ParseIP(strings.TrimSpace(qFirst(q, "ipv6"))); parsed != nil && parsed.To4() == nil {
		deviceMap["ipv6"] = parsed.String()
	}
	if len(deviceMap) > 0 {
		reqMap["device"] = deviceMap
	}
}

// buildGETContentMap builds the content sub-object from content-related query params.
// Returns nil when no content params are present.
func buildGETContentMap(q url.Values) map[string]interface{} {
	contentMap := map[string]interface{}{}
	cw := newMapWriter(q, contentMap)
	cw.text("id", "cid")
	cw.text("title", "ctitle")
	cw.text("series", "cseries", "rss_feed")
	cw.text("season", "cseason")
	cw.text("artist", "cartist")
	cw.text("album", "calbum")
	cw.text("isrc", "cisrc")
	cw.text("genre", "cgenre")
	cw.text("url", "curl", "url_override")
	cw.text("language", "clang")
	cw.text("langb", "clangb")
	cw.text("contentrating", "crating")
	cw.text("userrating", "cuserrating")
	cw.text("keywords", "ckeywords")
	cw.intN("episode", getDomainAny, "cepisode")
	cw.intN("prodq", getDomainInt8, "cprodq")
	cw.intN("context", getDomainInt8, "ccontext")
	cw.intN("qagmediarating", getDomainInt8, "cqagmediarating")
	cw.intN("sourcerelationship", getDomainInt8, "csourcerelationship")
	cw.intN("len", getDomainAny, "clen")
	cw.intN("embeddable", getDomainInt8, "cembeddable")
	cw.intN("livestream", getDomainInt8, "clivestream")
	cw.csv("cat", "ccat")
	cw.intN("cattax", getDomainNonNegative, "ccattax")
	if name := qFirst(q, "cchannel"); name != "" {
		contentMap["channel"] = map[string]interface{}{"name": name}
	}
	if name := qFirst(q, "cnetwork"); name != "" {
		contentMap["network"] = map[string]interface{}{"name": name}
	}
	return contentMap
}

// applyGETHeaderParamsToMap writes the device headers into reqMap. X-Device-User-Agent and
// X-Device-IP override the query params; User-Agent and X-Forwarded-For only fill gaps.
func applyGETHeaderParamsToMap(h http.Header, reqMap map[string]interface{}) {
	deviceMap := subMap(reqMap, "device")

	if xdua := strings.TrimSpace(h.Get("X-Device-User-Agent")); xdua != "" {
		deviceMap["ua"] = xdua
	} else if _, hasUA := deviceMap["ua"]; !hasUA {
		if ua := strings.TrimSpace(h.Get("User-Agent")); ua != "" {
			deviceMap["ua"] = ua
		}
	}

	applyGETIPToMap(h, deviceMap)

	if make := firstHeader(h, "X-Device-Make"); make != "" {
		deviceMap["make"] = make
	}
	if model := firstHeader(h, "X-Device-Model"); model != "" {
		deviceMap["model"] = model
	}
	if os := firstHeader(h, "X-Device-Os"); os != "" {
		deviceMap["os"] = os
	}

	if len(deviceMap) > 0 {
		reqMap["device"] = deviceMap
	}
}

func applyGETIPToMap(h http.Header, deviceMap map[string]interface{}) {
	if xdip := strings.TrimSpace(h.Get("X-Device-IP")); xdip != "" {
		if comma := strings.IndexByte(xdip, ','); comma >= 0 {
			xdip = xdip[:comma]
		}
		xdip = strings.TrimSpace(xdip)
		if parsed := net.ParseIP(xdip); parsed != nil {
			if parsed.To4() != nil {
				deviceMap["ip"] = xdip
			} else {
				deviceMap["ipv6"] = xdip
			}
		}
		return
	}

	// Transport headers are fallback only; don't overwrite a query-param-set ip.
	_, hasIP := deviceMap["ip"]
	_, hasIPv6 := deviceMap["ipv6"]
	if hasIP || hasIPv6 {
		return
	}

	if ip := firstHeader(h, "X-Forwarded-For", "X-Real-IP", "True-Client-IP"); ip != "" {
		if comma := strings.IndexByte(ip, ','); comma >= 0 {
			ip = ip[:comma]
		}
		ip = strings.TrimSpace(ip)
		if parsed := net.ParseIP(ip); parsed != nil {
			if parsed.To4() != nil {
				deviceMap["ip"] = ip
			} else {
				deviceMap["ipv6"] = ip
			}
		}
	}
}

// buildImpOverrideFromGET builds the merge patch applied to the stored imp.
func buildImpOverrideFromGET(h http.Header, q url.Values) (json.RawMessage, error) {
	impMap := map[string]interface{}{}

	if slot := qFirst(q, "slot"); slot != "" {
		impMap["tagid"] = slot
	}

	impExtMap := map[string]interface{}{}

	if sarid := qFirst(q, "sarid"); sarid != "" {
		impExtMap["prebid"] = map[string]interface{}{
			"storedauctionresponse": map[string]string{"id": sarid},
		}
	}

	if targeting := qFirst(q, "targeting"); targeting != "" {
		dataMap := map[string]interface{}{}
		if json.Unmarshal([]byte(targeting), &dataMap) == nil && len(dataMap) > 0 {
			impExtMap["data"] = dataMap
		}
	}

	if len(impExtMap) > 0 {
		impMap["ext"] = impExtMap
	}

	// An explicit mtype keeps only that media object; the others are set to null so the
	// merge patch removes them from the stored imp. An unknown mtype is dropped like any
	// other invalid param.
	switch getMediaTypes[qFirst(q, "mtype")] {
	case "video":
		if vm := buildSparseVideoParams(q); len(vm) > 0 {
			impMap["video"] = vm
		}
		impMap["banner"] = nil
		impMap["audio"] = nil
		impMap["native"] = nil
	case "audio":
		if am := buildSparseAudioParams(q); len(am) > 0 {
			impMap["audio"] = am
		}
		impMap["banner"] = nil
		impMap["video"] = nil
		impMap["native"] = nil
	case "banner":
		if bm := buildSparseBannerParams(q); len(bm) > 0 {
			impMap["banner"] = bm
		}
		impMap["video"] = nil
		impMap["audio"] = nil
		impMap["native"] = nil
	case "native":
		impMap["banner"] = nil
		impMap["video"] = nil
		impMap["audio"] = nil
	default:
		// Without mtype the media params apply to whichever media object the stored imp
		// has; applyGETImpPatch picks the matching map from "_deferred_media".
		deferredMedia := map[string]interface{}{}
		if bm := buildSparseBannerParams(q); len(bm) > 0 {
			deferredMedia["banner"] = bm
		}
		if vm := buildSparseVideoParams(q); len(vm) > 0 {
			deferredMedia["video"] = vm
		}
		if am := buildSparseAudioParams(q); len(am) > 0 {
			deferredMedia["audio"] = am
		}
		if len(deferredMedia) > 0 {
			impMap["_deferred_media"] = deferredMedia
		}
	}

	if player := strings.TrimSpace(h.Get("X-Device-Player")); player != "" {
		impMap["displaymanager"] = player
	}

	if len(impMap) == 0 {
		return nil, nil
	}
	return json.Marshal(impMap)
}

// getMediaTypes maps the accepted mtype values to the imp media object they select.
var getMediaTypes = map[string]string{
	"1": "banner", "ban": "banner",
	"2": "video", "vid": "video",
	"3": "audio", "aud": "audio",
	"4": "native", "nat": "native",
}

// applySharedAVParams writes all params shared between video and audio into m,
// including rqddurs/duration exclusivity enforcement.
func applySharedAVParams(q url.Values, m map[string]interface{}) {
	vw := newMapWriter(q, m)
	vw.intN("minduration", getDomainNonNegative, "mindur") // 0 is a valid lower bound
	vw.intN("maxduration", getDomainPositive, "maxdur")
	vw.intN("minbitrate", getDomainPositive, "minbr")
	vw.intN("maxbitrate", getDomainPositive, "maxbr")
	vw.intN("maxseq", getDomainPositive)
	vw.intN("maxextended", getDomainAny, "maxex") // -1 is valid per AdCOM (no end time)
	vw.intN("startdelay", getDomainAny)           // -1/-2 are valid AdCOM values
	vw.intN("poddur", getDomainPositive)
	vw.intN("podseq", getDomainInt8)                 // -1 = any pod
	vw.intN("sequence", getDomainNonNegative, "seq") // 0 is a valid sequence number
	vw.intN("slotinpod", getDomainInt8)              // -1 = any slot
	vw.intsN("protocols", getDomainInt8, "proto")
	vw.intsN("api", getDomainInt8)
	vw.intsN("delivery", getDomainInt8)
	vw.intsN("battr", getDomainInt8)
	vw.intsN("rqddurs", getDomainPositive)
	vw.csv("mimes")
	vw.float("mincpmpersec", "mincpms")
	vw.text("podid")
	enforceRqddursDurationExclusivity(m)
}

// enforceRqddursDurationExclusivity implements the OpenRTB 2.6 rule that rqddurs and
// minduration/maxduration are mutually exclusive. The losing side is set to nil so that
// RFC 7396 merge-patch semantics delete those fields from the stored request.
// When both sides appear in the GET params, rqddurs takes precedence.
func enforceRqddursDurationExclusivity(m map[string]interface{}) {
	_, hasRqddurs := m["rqddurs"]
	_, hasMin := m["minduration"]
	_, hasMax := m["maxduration"]

	if hasRqddurs {
		m["minduration"] = nil
		m["maxduration"] = nil
	} else if hasMin || hasMax {
		m["rqddurs"] = nil
	}
}

func buildSparseVideoParams(q url.Values) map[string]interface{} {
	m := map[string]interface{}{}
	applySharedAVParams(q, m)
	// w and h are validated as a pair so the square exception (n×n valid below minAdDim)
	// applies consistently with banner. When only one dimension is provided the standard
	// minimum still applies to that dimension alone.
	w, h := qInt(q, "w"), qInt(q, "h")
	if w > 0 && h > 0 {
		if isValidAdDim(w, h) {
			m["w"] = w
			m["h"] = h
		}
	} else {
		if w >= minAdDim {
			m["w"] = w
		}
		if h >= minAdDim {
			m["h"] = h
		}
	}
	vw := newMapWriter(q, m)
	vw.intN("skip", getDomainInt8)
	vw.intN("skipmin", getDomainInt8)
	vw.intN("skipafter", getDomainInt8)
	vw.intN("linearity", getDomainInt8)
	vw.intN("placement", getDomainInt8)
	vw.intN("plcmt", getDomainInt8)
	vw.intN("pos", getDomainInt8)
	vw.intN("playbackend", getDomainInt8)
	vw.intN("boxingallowed", getDomainInt8)
	vw.intsN("playbackmethod", getDomainInt8)
	vw.intsN("poddedupe", getDomainInt8)
	return m
}

func buildSparseAudioParams(q url.Values) map[string]interface{} {
	m := map[string]interface{}{}
	applySharedAVParams(q, m)
	vw := newMapWriter(q, m)
	vw.intN("stitched", getDomainInt8)
	vw.intN("feed", getDomainInt8)
	vw.intN("nvol", getDomainInt8) // 0 is a valid volume normalisation value
	return m
}

// minAdDim is the minimum pixel value accepted for any ad width or height.
// Dimensions below this threshold are not usable for ad serving.
const minAdDim = 10

// isValidAdDim reports whether a WxH pair is usable; square sizes are accepted below minAdDim.
func isValidAdDim(w, h int) bool {
	return w > 0 && h > 0 && (w == h || (w >= minAdDim && h >= minAdDim))
}

// appendSizeFormats appends valid WxH entries from the sizes CSV to formats and returns the result.
func appendSizeFormats(formats []map[string]interface{}, sizes []string) []map[string]interface{} {
	for _, s := range sizes {
		parts := strings.SplitN(s, "x", 2)
		if len(parts) != 2 {
			continue
		}
		sw, sh := qParseInt(parts[0]), qParseInt(parts[1])
		if isValidAdDim(sw, sh) {
			formats = append(formats, map[string]interface{}{"w": sw, "h": sh})
		}
	}
	return formats
}

func buildSparseBannerParams(q url.Values) map[string]interface{} {
	m := map[string]interface{}{}

	// ms=WxH fills the format list. Standalone w and h override top-level
	// banner dimensions independently; they do not affect the ms-derived format.
	if ms := qFirst(q, "ms"); ms != "" {
		if parts := strings.SplitN(ms, "x", 2); len(parts) == 2 {
			mw, mh := qParseInt(parts[0]), qParseInt(parts[1])
			if isValidAdDim(mw, mh) {
				m["format"] = appendSizeFormats([]map[string]interface{}{{"w": mw, "h": mh}}, qCSV(q, "sizes"))
			}
		}
	}
	// ow/oh are banner-specific dimension overrides; fall back to the generic w/h when absent.
	// w and h are validated as a pair so the square exception (n×n valid below minAdDim) applies.
	// When only one dimension is provided the standard minimum still applies to that dimension alone.
	w, h := qInt(q, "ow"), qInt(q, "oh")
	if w < 0 {
		w = qInt(q, "w")
	}
	if h < 0 {
		h = qInt(q, "h")
	}
	if w > 0 && h > 0 {
		if isValidAdDim(w, h) {
			m["w"] = w
			m["h"] = h
		}
	} else {
		if w >= minAdDim {
			m["w"] = w
		} else {
			w = 0
		}
		if h >= minAdDim {
			m["h"] = h
		} else {
			h = 0
		}
	}
	// When both dimensions are valid and no ms-derived format was set, synthesise the format entry.
	if _, hasFormat := m["format"]; !hasFormat && isValidAdDim(w, h) {
		m["format"] = appendSizeFormats([]map[string]interface{}{{"w": w, "h": h}}, qCSV(q, "sizes"))
	}

	vw := newMapWriter(q, m)
	vw.intN("pos", getDomainInt8)
	vw.intN("topframe", getDomainInt8)
	vw.intsN("battr", getDomainInt8)
	vw.intsN("btype", getDomainInt8)
	vw.intsN("expdir", getDomainInt8)
	vw.intsN("api", getDomainInt8)
	vw.csv("mimes")
	return m
}

// applyGETImpPatch merges impPatch into every imp, then the req.imp.N patches into their imp.
func applyGETImpPatch(requestJSON []byte, impPatch json.RawMessage, indexPatches map[int]map[string]interface{}) ([]byte, error) {
	if len(impPatch) == 0 && len(indexPatches) == 0 {
		return requestJSON, nil
	}

	var reqMap map[string]json.RawMessage
	if err := jsonutil.UnmarshalValid(requestJSON, &reqMap); err != nil {
		return nil, err
	}

	impsRaw, hasImps := reqMap["imp"]
	if !hasImps || len(impsRaw) == 0 {
		return requestJSON, nil
	}

	var imps []json.RawMessage
	if err := jsonutil.UnmarshalValid(impsRaw, &imps); err != nil {
		return nil, err
	}

	if len(impPatch) > 0 {
		var patchMap map[string]json.RawMessage
		if err := json.Unmarshal(impPatch, &patchMap); err != nil {
			return nil, err
		}
		deferredRaw, hasDeferred := patchMap["_deferred_media"]

		for i, imp := range imps {
			effectivePatch := impPatch
			if hasDeferred {
				var resolveErr error
				effectivePatch, resolveErr = resolveGETImpPatch(patchMap, deferredRaw, imp)
				if resolveErr != nil {
					return nil, fmt.Errorf("resolving deferred media for imp[%d]: %w", i, resolveErr)
				}
			} else {
				var transferErr error
				effectivePatch, transferErr = withTransferredMediaExt(imp, patchMap, impPatch)
				if transferErr != nil {
					return nil, fmt.Errorf("transferring media ext for imp[%d]: %w", i, transferErr)
				}
			}
			merged, err := jsonpatch.MergePatch(imp, effectivePatch)
			if err != nil {
				return nil, fmt.Errorf("applying GET imp patch to imp[%d]: %w", i, err)
			}
			imps[i] = merged
		}
	}

	for idx, patch := range indexPatches {
		if idx < 0 || idx >= len(imps) {
			continue
		}
		patchBytes, err := json.Marshal(patch)
		if err != nil {
			return nil, fmt.Errorf("marshaling per-imp patch for imp[%d]: %w", idx, err)
		}
		imps[idx], err = jsonpatch.MergePatch(imps[idx], patchBytes)
		if err != nil {
			return nil, fmt.Errorf("applying per-imp patch to imp[%d]: %w", idx, err)
		}
	}

	impsBytes, err := json.Marshal(imps)
	if err != nil {
		return nil, err
	}
	reqMap["imp"] = impsBytes
	return json.Marshal(reqMap)
}

// resolveGETImpPatch keeps, from the deferred media params, only those for the imp's media type.
func resolveGETImpPatch(patchMap map[string]json.RawMessage, deferredRaw json.RawMessage, imp json.RawMessage) (json.RawMessage, error) {
	var deferredMedia map[string]json.RawMessage
	if err := json.Unmarshal(deferredRaw, &deferredMedia); err != nil {
		return nil, err
	}

	effective := make(map[string]json.RawMessage, len(patchMap))
	for k, v := range patchMap {
		if k != "_deferred_media" {
			effective[k] = v
		}
	}

	if mediaType := detectStoredImpMediaType(imp); mediaType != "" {
		if mediaParams, ok := deferredMedia[mediaType]; ok {
			effective[mediaType] = mediaParams
		}
	}

	return json.Marshal(effective)
}

// withTransferredMediaExt moves the ext of the media object an explicit mtype removes onto
// the media object it selects, unless that one already has an ext.
func withTransferredMediaExt(imp json.RawMessage, patchMap map[string]json.RawMessage, patch json.RawMessage) (json.RawMessage, error) {
	var newMT string
	for _, mt := range []string{"video", "audio", "banner", "native"} {
		if v, ok := patchMap[mt]; ok && string(v) != "null" {
			newMT = mt
			break
		}
	}
	if newMT == "" {
		return patch, nil
	}

	var newMediaFields map[string]json.RawMessage
	if err := json.Unmarshal(patchMap[newMT], &newMediaFields); err != nil {
		return patch, nil
	}
	if _, alreadyHasExt := newMediaFields["ext"]; alreadyHasExt {
		return patch, nil
	}

	var impFields map[string]json.RawMessage
	if err := json.Unmarshal(imp, &impFields); err != nil {
		return patch, nil
	}

	var extToTransfer json.RawMessage
	for _, mt := range []string{"video", "audio", "banner", "native"} {
		if mt == newMT {
			continue
		}
		v, beingNulled := patchMap[mt]
		if !beingNulled || string(v) != "null" {
			continue
		}
		storedMedia, exists := impFields[mt]
		if !exists || string(storedMedia) == "null" {
			continue
		}
		var storedMediaFields map[string]json.RawMessage
		if err := json.Unmarshal(storedMedia, &storedMediaFields); err != nil {
			continue
		}
		ext, hasExt := storedMediaFields["ext"]
		if !hasExt || string(ext) == "null" {
			continue
		}
		extToTransfer = ext
		break
	}
	if len(extToTransfer) == 0 {
		return patch, nil
	}

	newMediaFields["ext"] = extToTransfer
	updatedMedia, err := json.Marshal(newMediaFields)
	if err != nil {
		return patch, err
	}
	updatedPatch := make(map[string]json.RawMessage, len(patchMap))
	for k, v := range patchMap {
		updatedPatch[k] = v
	}
	updatedPatch[newMT] = updatedMedia
	return json.Marshal(updatedPatch)
}

// detectStoredImpMediaType returns the first media type the imp has, in the order video, audio, banner, native.
func detectStoredImpMediaType(imp json.RawMessage) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(imp, &fields); err != nil {
		return ""
	}
	for _, mt := range []string{"video", "audio", "banner", "native"} {
		if raw, ok := fields[mt]; ok && len(raw) > 0 && string(raw) != "null" {
			return mt
		}
	}
	return ""
}

// droppedPathSegments are internal parser keys that req=, req.imp= and req.xxx must not set.
var droppedPathSegments = map[string]bool{
	"_deferred_media": true,
}

var (
	getBidRequestType = reflect.TypeOf(openrtb2.BidRequest{})
	getImpType        = reflect.TypeOf(openrtb2.Imp{})
)

// pathValue converts the value of a req.xxx param into the JSON value written at segs,
// where segs is relative to root. A string field of the OpenRTB model keeps the text as
// is, so req.app.bundle=123 gives "123" as it would in a POST body. Any other field, ext
// included, takes the value as JSON when it parses (3, true, null, {...}) and as a
// string otherwise. null removes the field whatever its type.
func pathValue(root reflect.Type, segs []string, raw string) interface{} {
	if raw != "null" && isStringField(root, segs) && !strings.HasPrefix(raw, `"`) {
		return raw
	}
	var v interface{}
	if unmarshalKeepingNumbers([]byte(raw), &v) != nil {
		return raw
	}
	return v
}

// isStringField reports whether segs names a string field of t, following json tags
// through structs, pointers and slice indexes.
func isStringField(t reflect.Type, segs []string) bool {
	for _, seg := range segs {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Slice, reflect.Array:
			if _, err := strconv.Atoi(seg); err != nil {
				return false
			}
			t = t.Elem()
		case reflect.Struct:
			field, ok := structFieldByJSONName(t, seg)
			if !ok {
				return false
			}
			t = field.Type
		default:
			return false
		}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() == reflect.String
}

func structFieldByJSONName(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if tagName, _, _ := strings.Cut(field.Tag.Get("json"), ","); tagName == name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// unmarshalKeepingNumbers decodes JSON like json.Unmarshal but keeps numbers as
// json.Number, so integers above 2^53 survive the round trip unchanged.
func unmarshalKeepingNumbers(data []byte, v interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("unexpected data after JSON value")
	}
	return nil
}

// stripDroppedKeys removes any key listed in droppedPathSegments from m, recursively.
func stripDroppedKeys(m map[string]interface{}) {
	for k := range droppedPathSegments {
		delete(m, k)
	}
	for _, v := range m {
		if child, ok := v.(map[string]interface{}); ok {
			stripDroppedKeys(child)
		}
	}
}

// mergeInto deep-merges src into dst: map values are merged recursively; all other
// values overwrite dst.
func mergeInto(dst, src map[string]interface{}) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]interface{}); ok {
			if dstMap, ok := dst[k].(map[string]interface{}); ok {
				mergeInto(dstMap, srcMap)
				continue
			}
		}
		dst[k] = v
	}
}

// setAtPath sets val at the given path in m, creating intermediate maps as needed.
// Array indexing is supported: when the next segment is a non-negative integer and
// m[key] is a []interface{}, the element at that index is accessed (out-of-bounds
// indices are silently skipped). Map values are deep-merged into existing maps.
func setAtPath(m map[string]interface{}, segs []string, val interface{}) {
	if len(segs) == 0 {
		return
	}
	key := segs[0]
	if len(segs) == 1 {
		if newMap, isMap := val.(map[string]interface{}); isMap {
			if existing, ok := m[key].(map[string]interface{}); ok {
				mergeInto(existing, newMap)
				return
			}
		}
		m[key] = val
		return
	}
	if idx, err := strconv.Atoi(segs[1]); err == nil {
		arr, _ := m[key].([]interface{})
		if idx < 0 || idx >= len(arr) {
			return
		}
		if len(segs) == 2 {
			if newMap, isMap := val.(map[string]interface{}); isMap {
				if existing, ok := arr[idx].(map[string]interface{}); ok {
					mergeInto(existing, newMap)
					return
				}
			}
			arr[idx] = val
		} else {
			if elemMap, ok := arr[idx].(map[string]interface{}); ok {
				setAtPath(elemMap, segs[2:], val)
			}
		}
		return
	}
	sub := subMap(m, key)
	m[key] = sub
	setAtPath(sub, segs[1:], val)
}

// applyGETDottedPaths processes all req.<path>=<value> query params and writes them
// into reqMap (req-level paths) or into impPatchMap / gp.impIndexPatches (imp paths).
// req.imp.field=val patches every imp; req.imp.N.field=val patches imp N only.
// req.imp=<json|base64> blob-merges into the every-imp patch.
// Paths containing a droppedPathSegments key are silently ignored.
func applyGETDottedPaths(q url.Values, reqMap, impPatchMap map[string]interface{}, gp *getParams, maxObjectBytes int64) error {
	for key := range q {
		if !strings.HasPrefix(key, "req.") {
			continue
		}
		path := key[4:] // strip "req."
		if path == "" {
			continue
		}
		segs := strings.Split(path, ".")
		skip := false
		for _, s := range segs {
			if s == "" || droppedPathSegments[s] {
				skip = true
				break
			}
		}
		if skip {
			continue
		}

		raw := qFirst(q, key)
		if maxObjectBytes > 0 && int64(len(raw)) > maxObjectBytes {
			return fmt.Errorf("req.%s value exceeds max size of %d bytes", path, maxObjectBytes)
		}

		if segs[0] == "imp" {
			if len(segs) == 1 {
				blob, err := parseReqParam(raw)
				if err != nil {
					return fmt.Errorf("req.imp: %w", err)
				}
				var blobMap map[string]interface{}
				if err := unmarshalKeepingNumbers(blob, &blobMap); err != nil {
					return fmt.Errorf("req.imp: %w", err)
				}
				stripDroppedKeys(blobMap)
				mergeInto(impPatchMap, blobMap)
				continue
			}
			rest := segs[1:]
			if idx, err := strconv.Atoi(rest[0]); err == nil {
				if len(rest) < 2 {
					continue // req.imp.0 with no sub-path — nothing to set
				}
				if gp.impIndexPatches == nil {
					gp.impIndexPatches = make(map[int]map[string]interface{})
				}
				if gp.impIndexPatches[idx] == nil {
					gp.impIndexPatches[idx] = map[string]interface{}{}
				}
				setAtPath(gp.impIndexPatches[idx], rest[1:], pathValue(getImpType, rest[1:], raw))
			} else {
				setAtPath(impPatchMap, rest, pathValue(getImpType, rest, raw))
			}
			continue
		}

		// An index targets an array of the stored request, so it waits for the merge.
		if segsContainNumeric(segs[1:]) {
			gp.reqIndexedPatches = append(gp.reqIndexedPatches, reqIndexedPatch{segs: segs, val: pathValue(getBidRequestType, segs, raw)})
			continue
		}
		setAtPath(reqMap, segs, pathValue(getBidRequestType, segs, raw))
	}
	return nil
}

// segsContainNumeric reports whether any segment in segs is a non-negative integer.
func segsContainNumeric(segs []string) bool {
	for _, s := range segs {
		if _, err := strconv.Atoi(s); err == nil {
			return true
		}
	}
	return false
}

// applyGETReqIndexedPatches applies the indexed req.xxx paths; an index out of range is dropped.
func applyGETReqIndexedPatches(requestJson []byte, patches []reqIndexedPatch) ([]byte, error) {
	var m map[string]interface{}
	if err := unmarshalKeepingNumbers(requestJson, &m); err != nil {
		return nil, err
	}
	for _, p := range patches {
		setAtPath(m, p.segs, p.val)
	}
	return json.Marshal(m)
}

// parseReqParam decodes a req= query param value from JSON or base64-encoded JSON.
func parseReqParam(raw string) ([]byte, error) {
	b := []byte(raw)
	if json.Valid(b) {
		return b, nil
	}
	for _, enc := range []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, err := enc.DecodeString(raw); err == nil && json.Valid(decoded) {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("value is neither valid JSON nor base64-encoded JSON")
}

// subMap returns the map at m[key], or a new map the caller must store back.
func subMap(m map[string]interface{}, key string) map[string]interface{} {
	sub, _ := m[key].(map[string]interface{})
	if sub == nil {
		sub = map[string]interface{}{}
	}
	return sub
}

// firstHeader returns the first non-empty value among the given header names.
func firstHeader(h http.Header, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(h.Get(name)); v != "" {
			return v
		}
	}
	return ""
}

// --- query param helpers ---

// getIntDomain defines the inclusive range of acceptable integer values for a GET param.
type getIntDomain struct{ min, max int }

var (
	getDomainAny         = getIntDomain{math.MinInt, math.MaxInt}
	getDomainInt8        = getIntDomain{math.MinInt8, math.MaxInt8}
	getDomainNonNegative = getIntDomain{0, math.MaxInt}
	getDomainPositive    = getIntDomain{1, math.MaxInt}
)

// qIntIn parses the first matching param as an int and returns (value, true) only
// when the parsed value falls within domain. Absent or malformed params return (0, false).
func qIntIn(q url.Values, domain getIntDomain, names ...string) (int, bool) {
	s := qFirst(q, names...)
	if s == "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < domain.min || v > domain.max {
		return 0, false
	}
	return v, true
}

// mapWriter is a thin helper that encapsulates the "read param → validate → write to map"
// pattern, making parameter definitions more uniform and reducing repetitive conditionals.
type mapWriter struct {
	q   url.Values
	dst map[string]interface{}
}

func newMapWriter(q url.Values, dst map[string]interface{}) mapWriter {
	return mapWriter{q: q, dst: dst}
}

// intN reads the first matching param, validates it within domain, and writes the integer
// to dstKey. When no names are provided dstKey is used as the param name.
func (w mapWriter) intN(dstKey string, domain getIntDomain, names ...string) {
	if v, ok := qIntIn(w.q, domain, append([]string{dstKey}, names...)...); ok {
		w.dst[dstKey] = v
	}
}

// text reads the first non-empty matching param and writes it to dstKey.
func (w mapWriter) text(dstKey string, names ...string) {
	if v := qFirst(w.q, append([]string{dstKey}, names...)...); v != "" {
		w.dst[dstKey] = v
	}
}

// intsN reads the first matching param as a comma-separated integer list, drops entries outside
// domain, and writes the result to dstKey.
func (w mapWriter) intsN(dstKey string, domain getIntDomain, names ...string) {
	if v := qIntsIn(w.q, domain, append([]string{dstKey}, names...)...); len(v) > 0 {
		w.dst[dstKey] = v
	}
}

// csv reads a comma-separated param and writes the resulting string slice to dstKey.
func (w mapWriter) csv(dstKey string, names ...string) {
	if v := qCSV(w.q, append([]string{dstKey}, names...)...); len(v) > 0 {
		w.dst[dstKey] = v
	}
}

// float reads the first matching param as a positive finite float64 and writes it to dstKey.
func (w mapWriter) float(dstKey string, names ...string) {
	if v, ok := qFloat(w.q, append([]string{dstKey}, names...)...); ok {
		w.dst[dstKey] = v
	}
}

// flag reads the first matching param and, when its value is "1" or "true", writes value to dstKey.
func (w mapWriter) flag(dstKey string, value interface{}, names ...string) {
	if v := qFirst(w.q, append([]string{dstKey}, names...)...); v == "1" || v == "true" {
		w.dst[dstKey] = value
	}
}

// qFirst returns the first non-empty value from the given param names (alias-aware).
func qFirst(q url.Values, names ...string) string {
	for _, name := range names {
		if v := q.Get(name); v != "" {
			return v
		}
	}
	return ""
}

// qCSV returns a parsed comma-separated list from the first matching param name.
func qCSV(q url.Values, names ...string) []string {
	v := qFirst(q, names...)
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}

// qInt returns the first matching param as an int, or -1 when it is absent or malformed:
// the GET interface drops invalid values so the stored request value applies.
func qInt(q url.Values, names ...string) int {
	return qParseInt(qFirst(q, names...))
}

func qParseInt(s string) int {
	if s == "" {
		return -1
	}
	i, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return i
}

// parseGDPRApplies reads gdpr_applies, which accepts 1/0 and true/false as on the AMP endpoint.
func parseGDPRApplies(value string) (int, bool) {
	switch value {
	case "1", "true":
		return 1, true
	case "0", "false":
		return 0, true
	}
	return 0, false
}

// qFloat returns the first matching param when it is a finite number above zero.
func qFloat(q url.Values, names ...string) (float64, bool) {
	s := qFirst(q, names...)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v, true
}

// qIntsIn parses a comma-separated string of integers from the first matching param,
// keeping only entries that fall within domain.
func qIntsIn(q url.Values, domain getIntDomain, names ...string) []int {
	s := qFirst(q, names...)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]int, 0, len(parts))
	for _, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err == nil && v >= domain.min && v <= domain.max {
			result = append(result, v)
		}
	}
	return result
}
