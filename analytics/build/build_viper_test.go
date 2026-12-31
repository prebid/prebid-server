package build

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadAnalyticsConfig reads the host config the same way the server does on startup.
func loadAnalyticsConfig(t *testing.T, yaml string) map[string]interface{} {
	t.Helper()

	v := viper.New()
	config.SetupViper(v, "", config.BidderInfos{})
	v.Set("gdpr.default_value", "0")
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader(yaml)))

	cfg, err := config.New(v, config.BidderInfos{}, func(name string) (openrtb_ext.BidderName, bool) {
		return openrtb_ext.BidderName(name), true
	})
	require.NoError(t, err)

	return cfg.Analytics
}

// newPubstackServer stands in for the pubstack API and counts configuration requests.
func newPubstackServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	requests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	return server, requests
}

func buildModules(t *testing.T, cfg map[string]interface{}) EnabledAnalytics {
	t.Helper()

	modules, ok := New(cfg).(EnabledAnalytics)
	require.True(t, ok)
	t.Cleanup(modules.Shutdown)

	return modules
}

// newLogFile returns a path for the file logger. It is not t.TempDir() because the logger keeps
// the file open, which makes the mandatory TempDir cleanup fail on Windows.
func newLogFile(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "analytics")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return filepath.ToSlash(filepath.Join(dir, "analytics.log"))
}

func TestNewFromViperDefaults(t *testing.T) {
	cfg := loadAnalyticsConfig(t, "")

	// these defaults are part of the public host config and must not change
	assert.Equal(t, map[string]interface{}{
		"file": map[string]interface{}{"filename": ""},
		"pubstack": map[string]interface{}{
			"enabled":                     false,
			"scopeid":                     "change-me",
			"endpoint":                    "https://s2s.pbstck.com/v1",
			"configuration_refresh_delay": "2h",
			"buffers":                     map[string]interface{}{"size": "2MB", "count": 100, "timeout": "900s"},
		},
		"agma": map[string]interface{}{
			"enabled": false,
			"endpoint": map[string]interface{}{
				"url":     "https://go.pbs.agma-analytics.de/v1/prebid-server",
				"timeout": "2s",
				"gzip":    false,
			},
			"buffers":  map[string]interface{}{"size": "2MB", "count": 100, "timeout": "15m"},
			"accounts": []interface{}{},
		},
	}, cfg)
	assert.Empty(t, buildModules(t, cfg))
}

func TestNewFromViperYAML(t *testing.T) {
	server, requests := newPubstackServer(t)
	logFile := newLogFile(t)

	// Only the documented keys, relying on defaults for everything else
	cfg := loadAnalyticsConfig(t, `
analytics:
  file:
    filename: "`+logFile+`"
  pubstack:
    enabled: true
    scopeid: "scope-1"
    endpoint: "`+server.URL+`"
  agma:
    enabled: true
    accounts:
    - code: "my-code"
      publisher_id: "123"
      site_app_id: "site-1"
`)

	modules := buildModules(t, cfg)

	assert.Contains(t, modules, "filelogger")
	assert.Contains(t, modules, "pubstack")
	assert.Contains(t, modules, "agma")
	assert.Eventually(t, func() bool { return requests.Load() > 0 }, time.Second, 10*time.Millisecond,
		"pubstack should use the configured endpoint")
}

func TestNewFromViperEnvVars(t *testing.T) {
	server, requests := newPubstackServer(t)

	t.Setenv("PBS_ANALYTICS_FILE_FILENAME", newLogFile(t))
	t.Setenv("PBS_ANALYTICS_PUBSTACK_ENABLED", "true")
	t.Setenv("PBS_ANALYTICS_PUBSTACK_SCOPEID", "scope-1")
	t.Setenv("PBS_ANALYTICS_PUBSTACK_ENDPOINT", server.URL)
	t.Setenv("PBS_ANALYTICS_PUBSTACK_CONFIGURATION_REFRESH_DELAY", "1h")
	t.Setenv("PBS_ANALYTICS_PUBSTACK_BUFFERS_COUNT", "5")
	t.Setenv("PBS_ANALYTICS_AGMA_ENABLED", "true")
	t.Setenv("PBS_ANALYTICS_AGMA_ENDPOINT_GZIP", "true")
	t.Setenv("PBS_ANALYTICS_AGMA_BUFFERS_COUNT", "5")

	// accounts is a list, so it can only come from the config file
	cfg := loadAnalyticsConfig(t, `
analytics:
  agma:
    accounts:
    - code: "my-code"
      publisher_id: "123"
`)

	modules := buildModules(t, cfg)

	assert.Contains(t, modules, "filelogger")
	assert.Contains(t, modules, "pubstack")
	assert.Contains(t, modules, "agma")
	assert.Eventually(t, func() bool { return requests.Load() > 0 }, time.Second, 10*time.Millisecond,
		"pubstack should use the configured endpoint")
}
