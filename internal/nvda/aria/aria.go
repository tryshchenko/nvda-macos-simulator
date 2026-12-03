// Package aria ports the ARIA lookup tables NVDA uses for browsers.
//
// Ported from NVDA source/aria.py.
package aria

import ct "nvda-web/internal/nvda/controltypes"

// LandmarkRoles maps landmark roles to their spoken names.
var LandmarkRoles = map[string]string{
	"banner":        "banner",
	"complementary": "complementary",
	"contentinfo":   "content info",
	"main":          "main",
	"navigation":    "navigation",
	"search":        "search",
	"form":          "form",
}

// HasPopupStates maps aria-haspopup values to states.
var HasPopupStates = map[string]ct.State{
	"true":    ct.StateHaspopup,
	"menu":    ct.StateHaspopup,
	"dialog":  ct.StateHaspopupDialog,
	"grid":    ct.StateHaspopupGrid,
	"listbox": ct.StateHaspopupList,
	"tree":    ct.StateHaspopupTree,
}

// SortStates maps the IA2 "sort" attribute to states.
var SortStates = map[string]ct.State{
	"descending": ct.StateSortedDescending,
	"ascending":  ct.StateSortedAscending,
	"other":      ct.StateSorted,
}
