// Package browsertest helps tests that need a browser.
package browsertest

import (
	"os"
	"testing"
)

// Unavailable skips a test when no browser could be started. On CI that is a failure,
// so that a broken setup cannot look like a pass.
func Unavailable(t testing.TB, err error) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatalf("no browser available: %v", err)
	}
	t.Skipf("no browser available: %v", err)
}
