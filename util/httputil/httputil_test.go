package httputil

import (
	"net"
	"net/http"
	"testing"

	"github.com/prebid/prebid-server/v4/util/iputil"
	"github.com/stretchr/testify/assert"
)

func TestFindIP(t *testing.T) {
	alwaysTrue := hardcodedResponseIPValidator{response: true}
	alwaysFalse := hardcodedResponseIPValidator{response: false}

	testCases := []struct {
		description   string
		trueClientIP  string
		xForwardedFor string
		xRealIP       string
		remoteAddr    string
		validator     iputil.IPValidator
		expectedIP    net.IP
		expectedVer   iputil.IPVersion
	}{
		{
			description: "No Address",
			expectedIP:  nil,
			expectedVer: iputil.IPvUnknown,
		},
		{
			description:   "False Validator - IPv4",
			trueClientIP:  "1.1.1.1",
			xForwardedFor: "2.2.2.2, 3.3.3.3",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysFalse,
			expectedIP:    nil,
			expectedVer:   iputil.IPvUnknown,
		},
		{
			description:   "False Validator - IPv6",
			trueClientIP:  "1111::",
			xForwardedFor: "2222::, 3333::",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5]",
			validator:     alwaysFalse,
			expectedIP:    nil,
			expectedVer:   iputil.IPvUnknown,
		},
		{
			description:   "True Validator - IPv4 - True Client IP",
			trueClientIP:  "1.1.1.1",
			xForwardedFor: "2.2.2.2, 3.3.3.3",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("1.1.1.1"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - True Client IP - Ignore Whitespace",
			trueClientIP:  "   1.1.1.1 ",
			xForwardedFor: "2.2.2.2, 3.3.3.3",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("1.1.1.1"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - X Forwarded For",
			trueClientIP:  "",
			xForwardedFor: "2.2.2.2, 3.3.3.3",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("2.2.2.2"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - X Forwarded For - Ignore Whitespace",
			trueClientIP:  "",
			xForwardedFor: "   2.2.2.2, 3.3.3.3 ",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("2.2.2.2"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - X Real IP",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4.4.4.4"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - X Real IP - Ignore Whitespace",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "   4.4.4.4 ",
			remoteAddr:    "5.5.5.5:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4.4.4.4"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv4 - Remote Address",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "",
			remoteAddr:    "5.5.5.5:80",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("5.5.5.5"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - IPv6 - True Client IP",
			trueClientIP:  "1111::",
			xForwardedFor: "2222::, 3333::",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("1111::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - True Client IP - Ignore Whitespace",
			trueClientIP:  "   1111:: ",
			xForwardedFor: "2222::, 3333::",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("1111::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - X Forwarded For",
			trueClientIP:  "",
			xForwardedFor: "2222::, 3333::",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("2222::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - X Forwarded For - Ignore Whitespace",
			trueClientIP:  "",
			xForwardedFor: "   2222::, 3333:: ",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("2222::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - X Real IP",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "4444::",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4444::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - X Real IP - Ignore Whitespace",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "    4444:: ",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4444::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - IPv6 - Remote Address",
			trueClientIP:  "",
			xForwardedFor: "",
			xRealIP:       "",
			remoteAddr:    "[5555::]:5",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("5555::"),
			expectedVer:   iputil.IPv6,
		},
		{
			description:   "True Validator - Malformed - All",
			trueClientIP:  "malformed",
			xForwardedFor: "malformed",
			xRealIP:       "malformed",
			remoteAddr:    "malformed",
			validator:     alwaysTrue,
			expectedIP:    nil,
			expectedVer:   iputil.IPvUnknown,
		},
		{
			description:   "True Validator - Malformed - Some",
			trueClientIP:  "malformed",
			xForwardedFor: "malformed",
			xRealIP:       "4.4.4.4",
			remoteAddr:    "malformed",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4.4.4.4"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - Malformed - X Forwarded For - IPv4",
			trueClientIP:  "malformed",
			xForwardedFor: "malformed, 4.4.4.4, 3333::, malformed",
			xRealIP:       "malformed",
			remoteAddr:    "malformed",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("4.4.4.4"),
			expectedVer:   iputil.IPv4,
		},
		{
			description:   "True Validator - Malformed - X Forwarded For - IPv6",
			trueClientIP:  "malformed",
			xForwardedFor: "malformed, 3333::, 4.4.4.4, malformed",
			xRealIP:       "malformed",
			remoteAddr:    "malformed",
			validator:     alwaysTrue,
			expectedIP:    net.ParseIP("3333::"),
			expectedVer:   iputil.IPv6,
		},
	}

	for _, test := range testCases {
		// Build Request
		request, err := http.NewRequest("GET", "http://anyurl.com", nil)
		if err != nil {
			t.Fatalf("Unable to create test http request. Err: %v", err)
		}
		if test.trueClientIP != "" {
			request.Header.Add("True-Client-IP", test.trueClientIP)
		}
		if test.xForwardedFor != "" {
			request.Header.Add("X-Forwarded-For", test.xForwardedFor)
		}
		if test.xRealIP != "" {
			request.Header.Add("X-Real-IP", test.xRealIP)
		}
		request.RemoteAddr = test.remoteAddr

		// Run Test
		ip, ver := FindIP(request, test.validator)

		// Assertions
		assert.Equal(t, test.expectedIP, ip, test.description+":ip")
		assert.Equal(t, test.expectedVer, ver, test.description+":ver")
	}
}

type hardcodedResponseIPValidator struct {
	response bool
}

func (v hardcodedResponseIPValidator) IsValid(net.IP, iputil.IPVersion) bool {
	return v.response
}

func TestFindIPFromHeaders(t *testing.T) {
	alwaysTrue := hardcodedResponseIPValidator{response: true}
	cloudFront := []IPHeader{{Name: "CloudFront-Viewer-Address", Format: IPHeaderFormatIPPort}, {Name: "X-Forwarded-For"}}

	testCases := []struct {
		description string
		headers     []IPHeader
		reqHeaders  map[string]string
		remoteAddr  string
		expectedIP  net.IP
		expectedVer iputil.IPVersion
	}{
		{
			description: "No headers configured - defaults read",
			reqHeaders:  map[string]string{"X-Real-IP": "4.4.4.4"},
			expectedIP:  net.ParseIP("4.4.4.4"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "Configured headers replace the defaults",
			headers:     []IPHeader{{Name: "X-Azure-ClientIP"}},
			reqHeaders:  map[string]string{"True-Client-IP": "1.1.1.1", "X-Azure-ClientIP": "6.6.6.6"},
			expectedIP:  net.ParseIP("6.6.6.6"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "Headers are read in configured order",
			headers:     []IPHeader{{Name: "X-Azure-ClientIP"}, {Name: "X-Forwarded-For"}},
			reqHeaders:  map[string]string{"X-Forwarded-For": "2.2.2.2", "X-Azure-ClientIP": "6.6.6.6"},
			expectedIP:  net.ParseIP("6.6.6.6"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "ip-port - IPv4 with port",
			headers:     cloudFront,
			reqHeaders:  map[string]string{"CloudFront-Viewer-Address": "7.7.7.7:46532"},
			expectedIP:  net.ParseIP("7.7.7.7"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "ip-port - IPv6 without brackets, port after last colon",
			headers:     cloudFront,
			reqHeaders:  map[string]string{"CloudFront-Viewer-Address": "2600:1f18::7:46532"},
			expectedIP:  net.ParseIP("2600:1f18::7"),
			expectedVer: iputil.IPv6,
		},
		{
			description: "ip-port - IPv6 with brackets",
			headers:     cloudFront,
			reqHeaders:  map[string]string{"CloudFront-Viewer-Address": "[2600:1f18::7]:46532"},
			expectedIP:  net.ParseIP("2600:1f18::7"),
			expectedVer: iputil.IPv6,
		},
		{
			description: "ip-port - comma list with ports",
			headers:     []IPHeader{{Name: "X-Forwarded-For", Format: IPHeaderFormatIPPort}},
			reqHeaders:  map[string]string{"X-Forwarded-For": "bad, 8.8.8.8:5000, 9.9.9.9:5001"},
			expectedIP:  net.ParseIP("8.8.8.8"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "ip format - value with a port is not read",
			headers:     []IPHeader{{Name: "X-Forwarded-For"}},
			reqHeaders:  map[string]string{"X-Forwarded-For": "8.8.8.8:5000"},
			remoteAddr:  "5.5.5.5:5",
			expectedIP:  net.ParseIP("5.5.5.5"),
			expectedVer: iputil.IPv4,
		},
		{
			description: "Falls back to the next header, then the remote address",
			headers:     cloudFront,
			reqHeaders:  map[string]string{"CloudFront-Viewer-Address": "garbage"},
			remoteAddr:  "5.5.5.5:5",
			expectedIP:  net.ParseIP("5.5.5.5"),
			expectedVer: iputil.IPv4,
		},
	}

	for _, test := range testCases {
		t.Run(test.description, func(t *testing.T) {
			request := &http.Request{Header: http.Header{}, RemoteAddr: test.remoteAddr}
			for k, v := range test.reqHeaders {
				request.Header.Add(k, v)
			}

			ip, ver := FindIPFromHeaders(request, alwaysTrue, test.headers)

			assert.Equal(t, test.expectedIP, ip)
			assert.Equal(t, test.expectedVer, ver)
		})
	}
}

func TestIPHeaderValidate(t *testing.T) {
	assert.NoError(t, IPHeader{Name: "X-Forwarded-For"}.Validate())
	assert.NoError(t, IPHeader{Name: "CloudFront-Viewer-Address", Format: IPHeaderFormatIPPort}.Validate())
	assert.Error(t, IPHeader{Name: " "}.Validate())
	assert.Error(t, IPHeader{Name: "X-Forwarded-For", Format: "forwarded"}.Validate())
}
