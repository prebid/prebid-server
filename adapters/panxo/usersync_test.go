package panxo

import (
	"net/url"
	"os"
	"testing"

	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/macros"
	"github.com/prebid/prebid-server/v4/usersync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// panxoBidderInfoFile reads static/bidder-info/panxo.yaml so that it is
// loaded by the same code Prebid Server uses at startup.
type panxoBidderInfoFile struct{}

func (panxoBidderInfoFile) Read() (map[string][]byte, error) {
	data, err := os.ReadFile("../../static/bidder-info/panxo.yaml")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"panxo.yaml": data}, nil
}

// The default user_sync.redirect_url of Prebid Server (config/config.go).
const defaultHostRedirectURL = "{{.ExternalURL}}/setuid?bidder={{.SyncerKey}}&gdpr={{.GDPR}}&gdpr_consent={{.GDPRConsent}}&gpp={{.GPP}}&gpp_sid={{.GPPSID}}&f={{.SyncType}}&uid={{.UserMacro}}"

func loadPanxoBidderInfo(t *testing.T) config.BidderInfos {
	t.Helper()
	infos, err := config.LoadBidderInfo(panxoBidderInfoFile{})
	require.NoError(t, err)
	require.Contains(t, infos, "panxo")
	return infos
}

func TestBidderInfo(t *testing.T) {
	info := loadPanxoBidderInfo(t)["panxo"]

	assert.Equal(t, uint16(1527), info.GVLVendorID)
	if assert.NotNil(t, info.OpenRTB) {
		assert.Equal(t, "2.6", info.OpenRTB.Version)
		assert.True(t, info.OpenRTB.GPPSupported)
	}
	if assert.NotNil(t, info.Syncer) {
		assert.Nil(t, info.Syncer.IFrame, "Panxo syncs by redirect only")
		if assert.NotNil(t, info.Syncer.Redirect) {
			assert.Equal(t, "{PANXO_UID}", info.Syncer.Redirect.UserMacro)
		}
	}
}

func TestUserSync(t *testing.T) {
	hostConfig := &config.Configuration{
		ExternalURL: "https://pbs.example.com",
		UserSync:    config.UserSync{RedirectURL: defaultHostRedirectURL},
	}
	syncers, errs := usersync.BuildSyncers(hostConfig, loadPanxoBidderInfo(t))
	require.Empty(t, errs)
	syncer, ok := syncers["panxo"]
	require.True(t, ok)

	assert.Equal(t, "panxo", syncer.Key())
	assert.Equal(t, usersync.SyncTypeRedirect, syncer.DefaultResponseFormat())
	assert.True(t, syncer.SupportsType([]usersync.SyncType{usersync.SyncTypeRedirect}))
	assert.False(t, syncer.SupportsType([]usersync.SyncType{usersync.SyncTypeIFrame}))

	tests := []struct {
		name             string
		privacy          macros.UserSyncPrivacy
		expectedURL      string
		expectedRedirect string
	}{
		{
			name:             "gdpr",
			privacy:          macros.UserSyncPrivacy{GDPR: "1", GDPRConsent: "CQAAAAAQAAAAAAKAAAENBAFgAAAAAAAAAAAAAAAAAAAA"},
			expectedURL:      "https://panxo-sys.com/usersync?gdpr=1&gdpr_consent=CQAAAAAQAAAAAAKAAAENBAFgAAAAAAAAAAAAAAAAAAAA&us_privacy=&gpp=&gpp_sid=&redir=https%3A%2F%2Fpbs.example.com%2Fsetuid%3Fbidder%3Dpanxo%26gdpr%3D1%26gdpr_consent%3DCQAAAAAQAAAAAAKAAAENBAFgAAAAAAAAAAAAAAAAAAAA%26gpp%3D%26gpp_sid%3D%26f%3Di%26uid%3D%7BPANXO_UID%7D",
			expectedRedirect: "https://pbs.example.com/setuid?bidder=panxo&gdpr=1&gdpr_consent=CQAAAAAQAAAAAAKAAAENBAFgAAAAAAAAAAAAAAAAAAAA&gpp=&gpp_sid=&f=i&uid={PANXO_UID}",
		},
		{
			name:             "us-privacy-and-gpp",
			privacy:          macros.UserSyncPrivacy{GDPR: "0", USPrivacy: "1YNN", GPP: "DBABLA~BVQqAAAAAgA.QA", GPPSID: "7"},
			expectedURL:      "https://panxo-sys.com/usersync?gdpr=0&gdpr_consent=&us_privacy=1YNN&gpp=DBABLA~BVQqAAAAAgA.QA&gpp_sid=7&redir=https%3A%2F%2Fpbs.example.com%2Fsetuid%3Fbidder%3Dpanxo%26gdpr%3D0%26gdpr_consent%3D%26gpp%3DDBABLA~BVQqAAAAAgA.QA%26gpp_sid%3D7%26f%3Di%26uid%3D%7BPANXO_UID%7D",
			expectedRedirect: "https://pbs.example.com/setuid?bidder=panxo&gdpr=0&gdpr_consent=&gpp=DBABLA~BVQqAAAAAgA.QA&gpp_sid=7&f=i&uid={PANXO_UID}",
		},
		{
			name:             "no-privacy-signals",
			privacy:          macros.UserSyncPrivacy{},
			expectedURL:      "https://panxo-sys.com/usersync?gdpr=&gdpr_consent=&us_privacy=&gpp=&gpp_sid=&redir=https%3A%2F%2Fpbs.example.com%2Fsetuid%3Fbidder%3Dpanxo%26gdpr%3D%26gdpr_consent%3D%26gpp%3D%26gpp_sid%3D%26f%3Di%26uid%3D%7BPANXO_UID%7D",
			expectedRedirect: "https://pbs.example.com/setuid?bidder=panxo&gdpr=&gdpr_consent=&gpp=&gpp_sid=&f=i&uid={PANXO_UID}",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sync, err := syncer.GetSync([]usersync.SyncType{usersync.SyncTypeRedirect}, test.privacy)
			require.NoError(t, err)
			assert.Equal(t, usersync.SyncTypeRedirect, sync.Type)
			assert.Equal(t, test.expectedURL, sync.URL)

			// The Panxo sync endpoint reads the consent parameters and the
			// redirect target, then replaces {PANXO_UID} with its user ID.
			syncURL, err := url.Parse(sync.URL)
			require.NoError(t, err)
			query := syncURL.Query()
			assert.Equal(t, test.privacy.GDPR, query.Get("gdpr"))
			assert.Equal(t, test.privacy.GDPRConsent, query.Get("gdpr_consent"))
			assert.Equal(t, test.privacy.USPrivacy, query.Get("us_privacy"))
			assert.Equal(t, test.privacy.GPP, query.Get("gpp"))
			assert.Equal(t, test.privacy.GPPSID, query.Get("gpp_sid"))
			assert.Equal(t, test.expectedRedirect, query.Get("redir"))
		})
	}
}
