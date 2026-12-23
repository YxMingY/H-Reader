package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Citation locations are derived from the source position in the current document.
type pdfLocations struct {
	documentID string
}

func newPDFLocations(documentID string) *pdfLocations {
	return &pdfLocations{documentID: documentID}
}

func (p *pdfLocations) remember(location PDFLocation) PDFLocation {
	location.DocumentID = p.documentID
	location.Ref = ""
	encoded, _ := json.Marshal(location)
	digest := sha256.Sum256(encoded)
	location.Ref = "pdf_" + hex.EncodeToString(digest[:12])
	return location
}

type pdfContextExcerpt struct {
	SourceType      string       `json:"sourceType,omitempty"`
	ID              string       `json:"id"`
	Ref             string       `json:"ref"`
	Page            int          `json:"page"`
	Rects           [][4]float64 `json:"rects,omitempty"`
	CoordinateSpace string       `json:"coordinateSpace,omitempty"`
	Text            string       `json:"text"`
	Part            string       `json:"part,omitempty"`
	Layout          string       `json:"layout,omitempty"`
	Offset          *int         `json:"offset,omitempty"`
	NextOffset      *int         `json:"nextOffset,omitempty"`
	BeforeRef       string       `json:"beforeRef,omitempty"`
	AfterRef        string       `json:"afterRef,omitempty"`
	Truncated       bool         `json:"truncated,omitempty"`
	Uncertain       bool         `json:"uncertain,omitempty"`
	Notice          string       `json:"notice,omitempty"`
}

func (p *pdfLocations) addSources(input []PDFSource, offset, characterLimit int) (string, []PDFSource) {
	return p.encodeSources(input, offset, characterLimit, nil)
}
func (p *pdfLocations) encodeSources(input []PDFSource, offset, characterLimit int, unread []int) (string, []PDFSource) {
	var excerpts []pdfContextExcerpt
	var saved []PDFSource
	remaining := characterLimit
	for index, source := range input {
		if source.Page < 1 {
			continue
		}
		location := p.remember(PDFLocation{PDFRegion: source.PDFRegion})
		source.Ref, source.DocumentID = location.Ref, location.DocumentID
		source.ID = fmt.Sprintf("S%d", offset+len(saved)+1)
		for _, adjacent := range []*PDFLocation{source.Before, source.After} {
			if adjacent != nil {
				*adjacent = p.remember(*adjacent)
			}
		}
		text := []rune(source.Text)
		if len(text) > remaining {
			// The frontend normally returns whole resumable blocks under this
			// limit. Preserve the location of an omitted block if it doesn't.
			if len(excerpts) > 0 {
				last := len(excerpts) - 1
				excerpts[last].Truncated = true
				excerpts[last].AfterRef = location.Ref
				saved[last].Truncated = true
				saved[last].After = &location
				break
			}
			text = text[:remaining]
			source.Truncated = true
			if source.Part != "" {
				next := len(text)
				if source.Offset != nil {
					next += *source.Offset
				}
				source.NextOffset = &next
			}
			source.Notice = fmt.Sprintf("This source exceeded the text limit; only its first %d characters are included.", characterLimit)
		}
		remaining -= len(text)
		excerpt := pdfContextExcerpt{SourceType: source.SourceType, ID: source.ID, Ref: source.Ref, Page: source.Page, Text: string(text),
			Rects: source.Rects, CoordinateSpace: source.CoordinateSpace,
			Truncated: source.Truncated, Uncertain: source.Uncertain, Notice: source.Notice,
			Part: source.Part, Layout: source.Layout, Offset: source.Offset, NextOffset: source.NextOffset}
		if strings.TrimSpace(excerpt.Text) == "" && source.SourceType != "selection" && source.SourceType != "screenshot" {
			excerpt.Notice = "No extractable text at this location. " + excerpt.Notice
		}
		if source.Before != nil {
			excerpt.BeforeRef = source.Before.Ref
		}
		if source.After != nil {
			excerpt.AfterRef = source.After.Ref
		}
		source.Text = ""
		excerpts = append(excerpts, excerpt)
		saved = append(saved, source)
		if remaining == 0 && index+1 < len(input) {
			next := p.remember(PDFLocation{PDFRegion: input[index+1].PDFRegion})
			saved[len(saved)-1].After = &next
			saved[len(saved)-1].Truncated = true
			excerpts[len(excerpts)-1].AfterRef = next.Ref
			excerpts[len(excerpts)-1].Truncated = true
			break
		}
	}
	encoded, _ := json.Marshal(struct {
		Sources     []pdfContextExcerpt `json:"sources"`
		UnreadPages []int               `json:"unreadPages,omitempty"`
	}{Sources: excerpts, UnreadPages: unread})
	return string(encoded), saved
}
