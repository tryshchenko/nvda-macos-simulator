package engine

import "nvda-web/internal/nvda/config"

// freshConfig matches NVDA's standard-dontShowWelcomeDialog.ini.
func freshConfig() *config.Config {
	c := config.Default()
	c.Format.ReportLinkType = false
	return c
}
