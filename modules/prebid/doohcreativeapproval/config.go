package doohcreativeapproval

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

const (
	defaultTimeoutMS            = 100
	defaultCacheSizeBytes       = 10 * 1024 * 1024
	minimumCacheSizeBytes       = 512 * 1024
	defaultMaxConcurrentLookups = 8
	defaultApprovedTTLSeconds   = 3600
	defaultRejectedTTLSeconds   = 300
	defaultPendingTTLSeconds    = 60
)

// moduleConfig is immutable once passed to the auction and refresh hooks.
type moduleConfig struct {
	Enabled              bool
	Endpoint             string
	Headers              map[string]string
	TimeoutMS            int
	CacheSizeBytes       int
	MaxConcurrentLookups int
	ApprovedTTLSeconds   int
	RejectedTTLSeconds   int
	PendingTTLSeconds    int
	ExemptBidders        map[string]struct{}
	cachePrefix          string
}

// Only these settings may be overridden by an account. Pointers distinguish
// omitted values from explicit false, zero or empty values.
type configOverrides struct {
	Enabled            *bool             `json:"enabled"`
	Endpoint           *string           `json:"endpoint"`
	Headers            map[string]string `json:"headers"`
	TimeoutMS          *int              `json:"timeout_ms"`
	ApprovedTTLSeconds *int              `json:"approved_ttl_seconds"`
	RejectedTTLSeconds *int              `json:"rejected_ttl_seconds"`
	PendingTTLSeconds  *int              `json:"pending_ttl_seconds"`
	ExemptBidders      []string          `json:"exempt_bidders"`
}

func parseModuleConfig(data json.RawMessage) (moduleConfig, error) {
	var host struct {
		configOverrides
		CacheSizeBytes       int `json:"cache_size_bytes"`
		MaxConcurrentLookups int `json:"max_concurrent_lookups"`
	}
	if len(data) > 0 {
		if err := jsonutil.UnmarshalValid(data, &host); err != nil {
			return moduleConfig{}, fmt.Errorf("failed to parse config: %w", err)
		}
	}

	cfg := moduleConfig{
		Enabled:              true,
		CacheSizeBytes:       host.CacheSizeBytes,
		MaxConcurrentLookups: host.MaxConcurrentLookups,
	}
	if cfg.CacheSizeBytes < 0 {
		return cfg, fmt.Errorf("cache_size_bytes cannot be negative")
	}
	if cfg.CacheSizeBytes == 0 {
		cfg.CacheSizeBytes = defaultCacheSizeBytes
	}
	if cfg.CacheSizeBytes < minimumCacheSizeBytes {
		return cfg, fmt.Errorf("cache_size_bytes must be at least %d", minimumCacheSizeBytes)
	}
	if cfg.MaxConcurrentLookups < 0 {
		return cfg, fmt.Errorf("max_concurrent_lookups cannot be negative")
	}
	if cfg.MaxConcurrentLookups == 0 {
		cfg.MaxConcurrentLookups = defaultMaxConcurrentLookups
	}
	return cfg.withOverrides(host.configOverrides)
}

func applyAccountConfig(base moduleConfig, data json.RawMessage) (moduleConfig, error) {
	if len(data) == 0 {
		return base, nil
	}

	var overrides configOverrides
	if err := jsonutil.UnmarshalValid(data, &overrides); err != nil {
		return base, fmt.Errorf("failed to parse account config: %w", err)
	}
	if overrides.Endpoint != nil && strings.TrimSpace(*overrides.Endpoint) == "" {
		if overrides.Enabled == nil || *overrides.Enabled {
			return base, fmt.Errorf("account endpoint is empty, omit endpoint to inherit the host URL or set enabled to false")
		}
		overrides.Endpoint = nil
	}
	return base.withOverrides(overrides)
}

func (cfg moduleConfig) withOverrides(values configOverrides) (moduleConfig, error) {
	if values.Enabled != nil {
		cfg.Enabled = *values.Enabled
	}
	if values.Endpoint != nil && *values.Endpoint != cfg.Endpoint {
		cfg.Endpoint = *values.Endpoint
		// Host credentials belong to the original endpoint.
		cfg.Headers = nil
	}
	if values.Headers != nil {
		cfg.Headers = values.Headers
	}
	if values.ExemptBidders != nil {
		cfg.ExemptBidders = make(map[string]struct{}, len(values.ExemptBidders))
		for _, bidder := range values.ExemptBidders {
			if name := strings.ToLower(strings.TrimSpace(bidder)); name != "" {
				cfg.ExemptBidders[name] = struct{}{}
			}
		}
	}

	if values.Endpoint != nil && cfg.Endpoint != "" {
		endpoint, err := url.ParseRequestURI(cfg.Endpoint)
		if err != nil || endpoint.Hostname() == "" {
			return cfg, fmt.Errorf("endpoint is invalid, expected an absolute URL with a host")
		}
		if endpoint.Scheme != "http" && endpoint.Scheme != "https" {
			return cfg, fmt.Errorf("endpoint scheme must be http or https")
		}
	}
	for name := range values.Headers {
		if strings.TrimSpace(name) == "" {
			return cfg, fmt.Errorf("headers cannot contain an empty header name")
		}
	}
	if values.Endpoint != nil || values.Headers != nil {
		// A new approval service must not inherit decisions or in-flight work
		// from the old one. The ID sent to the publisher stays stable.
		headers, err := jsonutil.Marshal(cfg.Headers)
		if err != nil {
			return cfg, fmt.Errorf("failed to encode approval headers: %w", err)
		}
		scope := sha256.Sum256(append(headers, cfg.Endpoint...))
		cfg.cachePrefix = string(scope[:])
	}

	for _, setting := range []struct {
		name         string
		value        *int
		override     *int
		defaultValue int
	}{
		{"timeout_ms", &cfg.TimeoutMS, values.TimeoutMS, defaultTimeoutMS},
		{"approved_ttl_seconds", &cfg.ApprovedTTLSeconds, values.ApprovedTTLSeconds, defaultApprovedTTLSeconds},
		{"rejected_ttl_seconds", &cfg.RejectedTTLSeconds, values.RejectedTTLSeconds, defaultRejectedTTLSeconds},
		{"pending_ttl_seconds", &cfg.PendingTTLSeconds, values.PendingTTLSeconds, defaultPendingTTLSeconds},
	} {
		if setting.override != nil {
			*setting.value = *setting.override
		}
		if *setting.value < 0 {
			return cfg, fmt.Errorf("%s cannot be negative", setting.name)
		}
		if *setting.value == 0 {
			*setting.value = setting.defaultValue
		}
	}
	return cfg, nil
}

func ttlForStatus(cfg moduleConfig, status approvalStatus) int {
	switch status {
	case approvalStatusApproved:
		return cfg.ApprovedTTLSeconds
	case approvalStatusRejected:
		return cfg.RejectedTTLSeconds
	default:
		return cfg.PendingTTLSeconds
	}
}
