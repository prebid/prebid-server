package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enrichWith parses adm, lets change edit the first InLine, and writes the changes back.
func enrichWith(t *testing.T, adm string, change func(inline *InLine)) (string, bool) {
	t.Helper()
	vast, err := ParseVastAdm(adm)
	require.NoError(t, err)
	ad := ExtractFirstAd(vast)
	require.NotNil(t, ad)
	require.NotNil(t, ad.InLine)

	before := ad.DeepCopy().InLine
	change(ad.InLine)

	result, changed, err := ApplyInLineChanges(adm, before, ad.InLine)
	require.NoError(t, err)
	return result, changed
}

func TestApplyInLineChanges_InsertsAndKeepsEverythingElse(t *testing.T) {
	adm := `<VAST version="4.2"><Ad id="a1" conditionalAd="false"><InLine><AdSystem>DSP</AdSystem><AdTitle>T</AdTitle>` +
		`<AdServingId>srv-1</AdServingId><Category authority="https://iabtechlab.com">IAB1</Category>` +
		`<AdVerifications><Verification vendor="ias"/></AdVerifications>` +
		`<Creatives><Creative id="c1"><Linear><Duration>00:00:15</Duration><MediaFiles><MediaFile type="video/mp4"><![CDATA[https://m.mp4]]></MediaFile></MediaFiles>` +
		`<Icons><Icon program="AdChoices"/></Icons></Linear></Creative></Creatives></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Pricing = &Pricing{Model: "CPM", Currency: "USD", Value: "1.5"}
		inline.Advertiser = "brand.com"
		inline.Extensions = &Extensions{Extension: []ExtensionXML{{Type: "iab_category", InnerXML: "<Category>IAB1</Category>"}}}
	})

	assert.True(t, changed)
	expected := strings.Replace(adm, `<Creatives>`,
		`<Pricing model="CPM" currency="USD">1.5</Pricing><Advertiser>brand.com</Advertiser><Creatives>`, 1)
	expected = strings.Replace(expected, `</Creatives></InLine>`,
		`</Creatives><Extensions><Extension type="iab_category"><Category>IAB1</Category></Extension></Extensions></InLine>`, 1)
	assert.Equal(t, expected, result, "only the new elements are added; every other byte stays")
}

func TestApplyInLineChanges_ReplacesExistingElements(t *testing.T) {
	adm := `<VAST version="4.0"><Ad><InLine><AdSystem>DSP</AdSystem>` +
		`<Pricing model="CPM" currency="EUR"><![CDATA[2.0]]></Pricing><Advertiser>old.com</Advertiser>` +
		`<Creatives><Creative><Linear><Duration>00:00:10</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Pricing = &Pricing{Model: "CPM", Currency: "USD", Value: "1.5"}
		inline.Advertiser = "new.com"
		inline.Creatives.Creative[0].Linear.Duration = "00:00:30"
	})

	assert.True(t, changed)
	assert.Equal(t, `<VAST version="4.0"><Ad><InLine><AdSystem>DSP</AdSystem>`+
		`<Pricing model="CPM" currency="USD">1.5</Pricing><Advertiser>new.com</Advertiser>`+
		`<Creatives><Creative><Linear><Duration>00:00:30</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`, result)
}

func TestApplyInLineChanges_AppendsToExistingExtensions(t *testing.T) {
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem>` +
		`<Extensions><Extension type="dsp"><Data>x</Data></Extension></Extensions></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Extensions.Extension = append(inline.Extensions.Extension, ExtensionXML{Type: "openrtb", InnerXML: "<BidID>b1</BidID>"})
	})

	assert.True(t, changed)
	assert.Equal(t, `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem>`+
		`<Extensions><Extension type="dsp"><Data>x</Data></Extension><Extension type="openrtb"><BidID>b1</BidID></Extension></Extensions>`+
		`</InLine></Ad></VAST>`, result)
}

func TestApplyInLineChanges_OpensSelfClosingElements(t *testing.T) {
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><Extensions/>` +
		`<Creatives><Creative><Linear skipoffset="00:00:05"/></Creative></Creatives></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Extensions.Extension = append(inline.Extensions.Extension, ExtensionXML{Type: "openrtb", InnerXML: "<BidID>b1</BidID>"})
		inline.Creatives.Creative[0].Linear.Duration = "00:00:15"
	})

	assert.True(t, changed)
	assert.Equal(t, `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem>`+
		`<Extensions><Extension type="openrtb"><BidID>b1</BidID></Extension></Extensions>`+
		`<Creatives><Creative><Linear skipoffset="00:00:05"><Duration>00:00:15</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`, result)
}

func TestApplyInLineChanges_KeepsNamespacePrefixWhenOpening(t *testing.T) {
	adm := `<VAST version="4.0" xmlns:v="urn:x"><Ad><v:InLine><AdSystem>DSP</AdSystem><v:Extensions/>` +
		`<Creatives><Creative><v:Linear skipoffset="00:00:05"/></Creative></Creatives></v:InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Extensions.Extension = append(inline.Extensions.Extension, ExtensionXML{Type: "openrtb", InnerXML: "<BidID>b1</BidID>"})
		inline.Creatives.Creative[0].Linear.Duration = "00:00:15"
	})

	assert.True(t, changed)
	assert.Contains(t, result, `<v:Extensions><Extension type="openrtb"><BidID>b1</BidID></Extension></v:Extensions>`)
	assert.Contains(t, result, `<v:Linear skipoffset="00:00:05"><Duration>00:00:15</Duration></v:Linear>`)
	_, err := ParseVastAdm(result)
	assert.NoError(t, err, "the output must stay well-formed XML")
}

func TestApplyInLineChanges_InsertsBeforeCreatives(t *testing.T) {
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><AdTitle>T</AdTitle>` +
		`<Creatives><Creative><Linear><Duration>00:00:15</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`

	result, _ := enrichWith(t, adm, func(inline *InLine) {
		inline.Pricing = &Pricing{Model: "CPM", Currency: "USD", Value: "1.5"}
		inline.Advertiser = "brand.com"
	})

	assert.Equal(t, `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><AdTitle>T</AdTitle>`+
		`<Pricing model="CPM" currency="USD">1.5</Pricing><Advertiser>brand.com</Advertiser>`+
		`<Creatives><Creative><Linear><Duration>00:00:15</Duration></Linear></Creative></Creatives></InLine></Ad></VAST>`, result)
}

func TestApplyInLineChanges_EscapesValues(t *testing.T) {
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem></InLine></Ad></VAST>`

	result, _ := enrichWith(t, adm, func(inline *InLine) {
		inline.Advertiser = `a&b<c>.com`
		inline.Pricing = &Pricing{Model: "CPM", Currency: `US"D`, Value: "1"}
	})

	assert.Contains(t, result, `<Advertiser>a&amp;b&lt;c&gt;.com</Advertiser>`)
	assert.Contains(t, result, `currency="US&#34;D"`)
}

func TestApplyInLineChanges_OnlyTouchesTheFirstAd(t *testing.T) {
	adm := `<VAST version="4.0"><Ad id="1"><InLine><AdSystem>A</AdSystem></InLine></Ad>` +
		`<Ad id="2"><InLine><AdSystem>B</AdSystem></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Advertiser = "brand.com"
	})

	assert.True(t, changed)
	assert.Equal(t, `<VAST version="4.0"><Ad id="1"><InLine><AdSystem>A</AdSystem><Advertiser>brand.com</Advertiser></InLine></Ad>`+
		`<Ad id="2"><InLine><AdSystem>B</AdSystem></InLine></Ad></VAST>`, result)
}

func TestApplyInLineChanges_NoChange(t *testing.T) {
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><Advertiser>brand.com</Advertiser></InLine></Ad></VAST>`

	result, changed := enrichWith(t, adm, func(inline *InLine) {
		inline.Extensions = &Extensions{} // created empty, nothing added
	})

	assert.False(t, changed)
	assert.Equal(t, adm, result)
}

func TestApplyInLineChanges_WrapperHasNoInLine(t *testing.T) {
	adm := `<VAST version="4.0"><Ad><Wrapper><AdSystem>DSP</AdSystem><VASTAdTagURI><![CDATA[https://next]]></VASTAdTagURI></Wrapper></Ad></VAST>`

	result, changed, err := ApplyInLineChanges(adm, &InLine{}, &InLine{Advertiser: "brand.com"})

	assert.ErrorIs(t, err, ErrNoInLine)
	assert.False(t, changed)
	assert.Equal(t, adm, result)
}
