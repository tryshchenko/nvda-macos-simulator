// Package config holds the NVDA settings that affect browser output.
//
// Ported from NVDA source/config/configSpec.py. Defaults match upstream.
package config

// TableHeaders selects which table headers are reported.
type TableHeaders int

const (
	TableHeadersOff TableHeaders = iota
	TableHeadersRowsAndColumns
	TableHeadersRows
	TableHeadersColumns
)

// Config is the subset of NVDA configuration that the port honours.
type Config struct {
	// [presentation]
	ReportMultiSelect               bool
	ReportKeyboardShortcuts         bool
	ReportObjectPositionInformation bool
	ReportObjectDescriptions        bool
	ReportDynamicContentChanges     bool

	// [virtualBuffers]
	MaxLineLength                int
	UseScreenLayout              bool
	AutoPassThroughOnFocusChange bool
	AutoPassThroughOnCaretMove   bool

	// [annotations]
	ReportDetails         bool
	ReportAriaDescription bool

	// [documentFormatting]
	Format Format
}

// Format is NVDA's documentFormatting section.
type Format struct {
	ReportRevisions       bool
	ReportEmphasis        bool
	ReportHighlight       bool
	ReportSpellingErrors  bool
	ReportTables          bool
	IncludeLayoutTables   bool
	ReportTableHeaders    TableHeaders
	ReportTableCellCoords bool
	ReportLinks           bool
	ReportLinkType        bool
	ReportGraphics        bool
	ReportLists           bool
	ReportHeadings        bool
	ReportBlockQuotes     bool
	ReportGroupings       bool
	ReportLandmarks       bool
	ReportArticles        bool
	ReportFrames          bool
	ReportFigures         bool
	ReportClickable       bool
}

// Default returns NVDA's default settings.
func Default() *Config {
	return &Config{
		ReportKeyboardShortcuts:         true,
		ReportObjectPositionInformation: true,
		ReportObjectDescriptions:        true,
		ReportDynamicContentChanges:     true,
		MaxLineLength:                   100,
		UseScreenLayout:                 true,
		AutoPassThroughOnFocusChange:    true,
		ReportDetails:                   true,
		ReportAriaDescription:           true,
		Format: Format{
			ReportRevisions:       true,
			ReportHighlight:       true,
			ReportSpellingErrors:  true,
			ReportTables:          true,
			ReportTableHeaders:    TableHeadersRowsAndColumns,
			ReportTableCellCoords: true,
			ReportLinks:           true,
			ReportLinkType:        true,
			ReportGraphics:        true,
			ReportLists:           true,
			ReportHeadings:        true,
			ReportBlockQuotes:     true,
			ReportGroupings:       true,
			ReportLandmarks:       true,
			ReportFrames:          true,
			ReportFigures:         true,
			ReportClickable:       true,
		},
	}
}

// LineLimits returns the wrapping settings for browse mode lines.
func (c *Config) LineLimits() (maxLength int, screenLayout bool) {
	return c.MaxLineLength, c.UseScreenLayout
}
