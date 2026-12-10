package model

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"sort"
	"strings"
)

// ErrNoInLine is returned when the first Ad of a VAST document has no InLine element.
var ErrNoInLine = errors.New("first Ad has no InLine element")

// ApplyInLineChanges writes into adm the changes an enricher made to the first Ad's InLine.
// before is a copy of that InLine taken before enrichment, after is the enriched InLine.
//
// Only the elements that changed are written (Pricing, Advertiser, new Extension elements,
// Linear Duration). Every other byte of adm is kept as it was, so elements and attributes
// that the model does not know (AdVerifications, Category, Icons, CompanionAds...) survive.
// It returns the new AdM and whether anything changed.
func ApplyInLineChanges(adm string, before, after *InLine) (string, bool, error) {
	if before == nil || after == nil {
		return adm, false, ErrNoInLine
	}
	layout, err := locateFirstInLine(adm)
	if err != nil {
		return adm, false, err
	}

	var edits []edit
	// New <Pricing> and <Advertiser> come before <Creatives>, as in the VAST 3 and 4 schemas.
	var newBeforeCreatives strings.Builder
	// A new <Extensions> block goes at the end of <InLine>.
	var newAtEnd strings.Builder

	if after.Pricing != nil && (before.Pricing == nil || *before.Pricing != *after.Pricing) {
		pricing, err := encodeElement("Pricing", after.Pricing)
		if err != nil {
			return adm, false, err
		}
		if layout.pricing.found {
			edits = append(edits, replaceElement(layout.pricing, pricing))
		} else {
			newBeforeCreatives.WriteString(pricing)
		}
	}

	if after.Advertiser != before.Advertiser {
		advertiser, err := encodeElement("Advertiser", after.Advertiser)
		if err != nil {
			return adm, false, err
		}
		if layout.advertiser.found {
			edits = append(edits, replaceElement(layout.advertiser, advertiser))
		} else {
			newBeforeCreatives.WriteString(advertiser)
		}
	}

	if added := addedExtensions(before, after); len(added) > 0 {
		var extensions strings.Builder
		for _, extension := range added {
			encoded, err := encodeElement("Extension", extension)
			if err != nil {
				return adm, false, err
			}
			extensions.WriteString(encoded)
		}
		if layout.extensions.found {
			edits = append(edits, insertAtEnd(adm, layout.extensions, extensions.String()))
		} else {
			newAtEnd.WriteString("<Extensions>" + extensions.String() + "</Extensions>")
		}
	}

	for i, creative := range layout.creatives {
		durationBefore, durationAfter := linearDuration(before, i), linearDuration(after, i)
		if durationAfter == durationBefore || !creative.linear.found {
			continue
		}
		duration, err := encodeElement("Duration", durationAfter)
		if err != nil {
			return adm, false, err
		}
		if creative.duration.found {
			edits = append(edits, replaceElement(creative.duration, duration))
		} else {
			edits = append(edits, insertAtStart(adm, creative.linear, duration))
		}
	}

	if newBeforeCreatives.Len() > 0 {
		if layout.creativesBlock.found {
			edits = append(edits, edit{start: layout.creativesBlock.start, end: layout.creativesBlock.start, text: newBeforeCreatives.String()})
		} else {
			newAtEnd.WriteString(newBeforeCreatives.String())
		}
	}
	if newAtEnd.Len() > 0 {
		edits = append(edits, insertAtEnd(adm, layout.inline, newAtEnd.String()))
	}

	if len(edits) == 0 {
		return adm, false, nil
	}
	return applyEdits(adm, edits), true, nil
}

// element is the position of one element in the AdM, as byte offsets.
// The element is adm[start:end]; its content is adm[contentStart:contentEnd].
type element struct {
	// tagName is the name as written in the AdM, with its namespace prefix if any (v:Linear).
	tagName      string
	start        int
	contentStart int
	contentEnd   int
	end          int
	selfClosing  bool
	found        bool
}

// creativeLayout is the position of the Linear and Duration of one <Creative>.
type creativeLayout struct {
	linear   element
	duration element
}

// inLineLayout is the position of the first Ad's InLine and of the children enrichment touches.
type inLineLayout struct {
	inline     element
	pricing    element
	advertiser element
	extensions element
	// creativesBlock is the <Creatives> element itself.
	creativesBlock element
	// creatives has one entry per <Creative> of <Creatives>, in document order,
	// matching InLine.Creatives.Creative after parsing.
	creatives []creativeLayout
}

// locateFirstInLine reads adm once and records where the first Ad's InLine elements are.
func locateFirstInLine(adm string) (inLineLayout, error) {
	var layout inLineLayout
	decoder := xml.NewDecoder(strings.NewReader(adm))

	var path []string  // local names from the root to the current element
	var open []element // the elements in path, still waiting for their end tag
	adCount := 0

	for {
		tokenStart := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return layout, err
		}

		switch t := token.(type) {
		case xml.StartElement:
			contentStart := int(decoder.InputOffset())
			path = append(path, t.Name.Local)
			open = append(open, element{
				tagName:      writtenTagName(adm, tokenStart),
				start:        tokenStart,
				contentStart: contentStart,
				selfClosing:  strings.HasSuffix(adm[tokenStart:contentStart], "/>"),
			})
			if pathIs(path, "VAST", "Ad") {
				adCount++
			}
			if adCount == 1 && pathIs(path, "VAST", "Ad", "InLine", "Creatives", "Creative") {
				layout.creatives = append(layout.creatives, creativeLayout{})
			}

		case xml.EndElement:
			closed := open[len(open)-1]
			closed.contentEnd = tokenStart
			closed.end = int(decoder.InputOffset())
			closed.found = true
			if closed.selfClosing {
				closed.contentEnd = closed.contentStart
			}
			if adCount == 1 {
				layout.record(path, closed)
			}
			if adCount == 1 && pathIs(path, "VAST", "Ad") {
				// Only the first Ad is enriched.
				return layout.checked()
			}
			path = path[:len(path)-1]
			open = open[:len(open)-1]
		}
	}
	return layout.checked()
}

// record keeps the position of an element enrichment may touch. The first one wins.
func (layout *inLineLayout) record(path []string, closed element) {
	switch {
	case pathIs(path, "VAST", "Ad", "InLine"):
		layout.inline = closed
	case pathIs(path, "VAST", "Ad", "InLine", "Pricing") && !layout.pricing.found:
		layout.pricing = closed
	case pathIs(path, "VAST", "Ad", "InLine", "Advertiser") && !layout.advertiser.found:
		layout.advertiser = closed
	case pathIs(path, "VAST", "Ad", "InLine", "Extensions") && !layout.extensions.found:
		layout.extensions = closed
	case pathIs(path, "VAST", "Ad", "InLine", "Creatives") && !layout.creativesBlock.found:
		layout.creativesBlock = closed
	case pathIs(path, "VAST", "Ad", "InLine", "Creatives", "Creative", "Linear"):
		current := &layout.creatives[len(layout.creatives)-1]
		if !current.linear.found {
			current.linear = closed
		}
	case pathIs(path, "VAST", "Ad", "InLine", "Creatives", "Creative", "Linear", "Duration"):
		current := &layout.creatives[len(layout.creatives)-1]
		if !current.duration.found {
			current.duration = closed
		}
	}
}

func (layout inLineLayout) checked() (inLineLayout, error) {
	if !layout.inline.found {
		return layout, ErrNoInLine
	}
	return layout, nil
}

func pathIs(path []string, names ...string) bool {
	if len(path) != len(names) {
		return false
	}
	for i := range names {
		if path[i] != names[i] {
			return false
		}
	}
	return true
}

// edit replaces adm[start:end] with text. An insertion has start == end.
type edit struct {
	start int
	end   int
	text  string
}

func replaceElement(target element, text string) edit {
	return edit{start: target.start, end: target.end, text: text}
}

// insertAtEnd adds text as the last content of target, opening a self-closing element if needed.
func insertAtEnd(adm string, target element, text string) edit {
	if target.selfClosing {
		return openSelfClosing(adm, target, text)
	}
	return edit{start: target.contentEnd, end: target.contentEnd, text: text}
}

// insertAtStart adds text as the first content of target, opening a self-closing element if needed.
func insertAtStart(adm string, target element, text string) edit {
	if target.selfClosing {
		return openSelfClosing(adm, target, text)
	}
	return edit{start: target.contentStart, end: target.contentStart, text: text}
}

// openSelfClosing turns <Name attr="x"/> into <Name attr="x">text</Name>, keeping its attributes.
func openSelfClosing(adm string, target element, text string) edit {
	startTag := strings.TrimSpace(strings.TrimSuffix(adm[target.start:target.contentStart], "/>"))
	return edit{start: target.start, end: target.end, text: startTag + ">" + text + "</" + target.tagName + ">"}
}

// writtenTagName returns the element name of the start tag at adm[start], as written,
// including its namespace prefix: "v:Linear" for <v:Linear skipoffset="5">.
func writtenTagName(adm string, start int) string {
	name := adm[start+1:]
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}
	return name
}

// applyEdits applies non-overlapping edits, from the end of adm to its start,
// so that the offsets of the edits not yet applied stay valid.
func applyEdits(adm string, edits []edit) string {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	result := adm
	for _, e := range edits {
		result = result[:e.start] + e.text + result[e.end:]
	}
	return result
}

func encodeElement(name string, value any) (string, error) {
	var buffer bytes.Buffer
	encoder := xml.NewEncoder(&buffer)
	if err := encoder.EncodeElement(value, xml.StartElement{Name: xml.Name{Local: name}}); err != nil {
		return "", err
	}
	if err := encoder.Flush(); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

func addedExtensions(before, after *InLine) []ExtensionXML {
	if after.Extensions == nil {
		return nil
	}
	countBefore := 0
	if before.Extensions != nil {
		countBefore = len(before.Extensions.Extension)
	}
	if len(after.Extensions.Extension) <= countBefore {
		return nil
	}
	return after.Extensions.Extension[countBefore:]
}

func linearDuration(inline *InLine, creativeIndex int) string {
	if inline.Creatives == nil || creativeIndex >= len(inline.Creatives.Creative) {
		return ""
	}
	linear := inline.Creatives.Creative[creativeIndex].Linear
	if linear == nil {
		return ""
	}
	return linear.Duration
}
