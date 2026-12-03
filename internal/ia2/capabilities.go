package ia2

// Capability says how well one part of IAccessible2 is reproduced.
type Capability struct {
	Feature string `json:"feature"`
	Status  string `json:"status"` // supported, approximated or unavailable
	Note    string `json:"note"`
}

// Capabilities is the compatibility matrix. Anything that is not "supported" can make
// announcements differ from NVDA on Windows.
var Capabilities = []Capability{
	{"Roles (MSAA and IA2)", "supported", "Derived from Chromium's internal role, checked against Chromium's Windows test dumps"},
	{"States", "supported", "Except the ones listed below"},
	{"Object attributes", "supported", "Those NVDA reads: xml-roles, tag, display, level, live regions, current, sort, haspopup, roledescription, ..."},
	{"Name, value, description", "supported", "Computed by Chromium"},
	{"Hypertext and embedded objects", "supported", "Offsets count code points, not UTF-16 units"},
	{"Tables and cells", "supported", "Coordinates, spans, headers, aria-rowindex and aria-colindex"},
	{"Relations", "supported", "labelledBy, describedBy, details, errorMessage, controllerFor; not flowsTo"},
	{"Frames and shadow DOM", "supported", "Including cross-origin frames and closed shadow roots"},
	{"Description source", "approximated", "CDP reports the text only; the source follows Blink's precedence rules"},
	{"Position in set", "approximated", "CDP does not report it; counted from the tree unless ARIA gives it"},
	{"Text attributes", "approximated", "Language, bold, italic, aria-invalid spelling and grammar"},
	{"Click action", "approximated", "Taken from DevTools' clickable flag; never reported inside editable content"},
	{"Caret and selection in rich text", "approximated", "Mapped from the DOM selection; collapsed white space can shift it"},
	{"Word movement in edit fields", "approximated", "macOS and Linux stop at the end of a word, Windows at the start of the next"},
	{"Events", "approximated", "Derived by comparing snapshots; text that appears and disappears between two is missed"},
	{"Actions", "approximated", "doAction is a scripted click; accSelect is a scripted focus. Both are logged as assisted"},
	{"Offscreen state", "approximated", "Compared with the viewport only, not with scrolling containers"},
	{"Visited links", "unavailable", "Browsers hide them from every script interface"},
	{"Image descriptions", "unavailable", "Chrome's \"To get missing image descriptions\" hint is not reproduced"},
	{"MathML speech", "unavailable", "Equations are announced by role and name only"},
	{"Spelling errors found by the browser", "unavailable", "Only aria-invalid is reported"},
	{"Native select popups", "unavailable", "The open popup is outside the page; use arrow keys on the closed control"},
	{"Windows focus and system dialogs", "unavailable", "There is no desktop"},
}
