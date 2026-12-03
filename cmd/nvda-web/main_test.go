package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"nvda-web/internal/browser/browsertest"
)

func cli(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var b bytes.Buffer
	err := run(t.Context(), args, &b)
	if err != nil && strings.Contains(err.Error(), "start browser") {
		browsertest.Unavailable(t, err)
	}
	return b.String(), err
}

func TestCLI(t *testing.T) {
	const good = "data:text/html,<html lang=en><title>T</title><main><p>Intro</p><h1>Hello</h1><button>Go</button></main>"
	const bad = "data:text/html,<html lang=en><title>T</title><main><h1>Hello</h1><button></button></main>"
	for _, tc := range []struct {
		args []string
		want string
		err  error
	}{
		{[]string{"read", good}, "main landmark  Intro\nheading  level 1  Hello\nbutton  Go\n", nil},
		{[]string{"press", good, "h", "tab"}, "h: Hello  heading  level 1\ntab: Go  button\n", nil},
		{[]string{"tree", good}, `ROLE_SYSTEM_PUSHBUTTON "Go" FOCUSABLE`, nil},
		{[]string{"audit", "-fail-on", "serious", good}, "0 confirmed", nil},
		{[]string{"audit", "-fail-on", "serious", bad}, "Button has no accessible name", errFindings},
		{[]string{"capabilities"}, "Visited links", nil},
	} {
		got, err := cli(t, tc.args...)
		if !errors.Is(err, tc.err) || !strings.Contains(got, tc.want) {
			t.Errorf("%v: err=%v\n got %q\nwant %q", tc.args, err, got, tc.want)
		}
	}
	for _, args := range [][]string{{"nope"}, {"read"}, {"audit", "-fail-on", "huge", good}} {
		if _, err := cli(t, args...); err == nil {
			t.Errorf("%v must fail", args)
		}
	}
}
