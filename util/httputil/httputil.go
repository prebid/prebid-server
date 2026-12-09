package httputil

import (
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/prebid/prebid-server/v4/util/iputil"
)

// IPHeaderFormat says how the value of a client IP header is written.
type IPHeaderFormat string

const (
	// IPHeaderFormatIP is a bare IPv4 or IPv6 address. It is the default.
	IPHeaderFormatIP IPHeaderFormat = "ip"
	// IPHeaderFormatIPPort is an address followed by a port: "203.0.113.7:443", "[2001:db8::1]:443", or an IPv6
	// address without brackets such as "2001:db8::1:443", where everything after the last colon is the port.
	// CloudFront's CloudFront-Viewer-Address header is written this way.
	IPHeaderFormatIPPort IPHeaderFormat = "ip-port"
)

// IPHeader is a request header that may carry the client's IP address. A value may hold several addresses separated
// by commas, as X-Forwarded-For does; they are tried from left to right.
type IPHeader struct {
	Name   string         `mapstructure:"name"`
	Format IPHeaderFormat `mapstructure:"format"`
}

// DefaultIPHeaders are the headers FindIP reads, in order, when no others are configured.
var DefaultIPHeaders = []IPHeader{
	{Name: "True-Client-IP", Format: IPHeaderFormatIP},
	{Name: "X-Forwarded-For", Format: IPHeaderFormatIP},
	{Name: "X-Real-IP", Format: IPHeaderFormatIP},
}

// Validate returns an error if the header has no name or an unknown format.
func (h IPHeader) Validate() error {
	if strings.TrimSpace(h.Name) == "" {
		return fmt.Errorf("client IP header has no name")
	}
	switch h.Format {
	case "", IPHeaderFormatIP, IPHeaderFormatIPPort:
		return nil
	default:
		return fmt.Errorf("client IP header %q has unknown format %q, expected %q or %q", h.Name, h.Format, IPHeaderFormatIP, IPHeaderFormatIPPort)
	}
}

type ContentEncoding string

const (
	ContentEncodingGZIP ContentEncoding = "gzip"
)

func (k ContentEncoding) Normalize() ContentEncoding {
	return ContentEncoding(strings.ToLower(string(k)))
}

// FindIP returns the first ip address found in the http request matching the predicate v, reading the default
// headers.
func FindIP(r *http.Request, v iputil.IPValidator) (net.IP, iputil.IPVersion) {
	return FindIPFromHeaders(r, v, nil)
}

// FindIPFromHeaders returns the first ip address matching the predicate v found in the given headers, in order, and
// then in the request's remote address. With no headers given it reads DefaultIPHeaders.
func FindIPFromHeaders(r *http.Request, v iputil.IPValidator, headers []IPHeader) (net.IP, iputil.IPVersion) {
	if len(headers) == 0 {
		headers = DefaultIPHeaders
	}

	for _, h := range headers {
		if ip, ver := findInHeader(r, v, h); ip != nil {
			return ip, ver
		}
	}

	if ip, ver := findRemoteAddr(r, v); ip != nil {
		return ip, ver
	}

	return nil, iputil.IPvUnknown
}

func findInHeader(r *http.Request, v iputil.IPValidator, h IPHeader) (net.IP, iputil.IPVersion) {
	value := r.Header.Get(h.Name)
	if value == "" {
		return nil, iputil.IPvUnknown
	}

	for _, p := range strings.Split(value, ",") {
		p = strings.TrimSpace(p)
		if h.Format == IPHeaderFormatIPPort {
			p = stripPort(p)
		}
		if ip, ver := iputil.ParseIP(p); ip != nil && v.IsValid(ip, ver) {
			return ip, ver
		}
	}
	return nil, iputil.IPvUnknown
}

// stripPort removes the port from an address written as "host:port", "[host]:port", or an IPv6 address without
// brackets followed by ":port". It returns the value unchanged if it has no port.
func stripPort(value string) string {
	if host, _, err := net.SplitHostPort(value); err == nil {
		return host
	}
	if i := strings.LastIndexByte(value, ':'); i > 0 && strings.Count(value, ":") > 1 {
		return value[:i]
	}
	return value
}

func findRemoteAddr(r *http.Request, v iputil.IPValidator) (net.IP, iputil.IPVersion) {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if ip, ver := iputil.ParseIP(host); ip != nil && v.IsValid(ip, ver) {
			return ip, ver
		}
	}
	return nil, iputil.IPvUnknown
}
