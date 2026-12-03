# nvda-web

A browser-only port of the [NVDA](https://github.com/nvaccess/nvda) screen reader's semantics, in Go.
It lets coding agents and CI use a website the way a blind keyboard user does, and reports what goes wrong.

No Windows, Node.js or browser extension. It needs Go 1.26 to build and Chrome or Chromium to run.

```
go build -o bin/nvda-web ./cmd/nvda-web

bin/nvda-web read https://example.com                    # the page as NVDA reads it
bin/nvda-web press https://example.com h tab enter       # press keys, hear the result
bin/nvda-web audit -axe https://example.com              # find problems
bin/nvda-web audit -format sarif -o a11y.sarif -fail-on serious URL    # in CI
```

## With an agent

`nvda-web mcp` is a local MCP server on stdio. For Claude Code:

```
claude mcp add nvda-web -- /path/to/bin/nvda-web mcp
```

The agent can navigate, press NVDA keys, read, list elements, inspect the accessibility tree, take
screenshots, and run audits. Add `-headed` to watch. Use test accounts: the agent really clicks things.

## What it reports

Findings are **confirmed**, **suspected**, for **manual review**, or **unsupported** (a check that could not
run, which is never a pass). Only confirmed findings can fail a build. Each has reproduction steps,
evidence, and a WCAG criterion where one applies.

The keyboard audit only presses keys. NVDA itself can focus and click things on the user's behalf in
browse mode; whenever that happens, the result says so under `assisted`.

## How close is it to NVDA?

It runs NVDA's own Chrome system tests: 224 of 258 expectations pass. See
[measured compatibility](docs/COMPATIBILITY.md), [what was ported and what differs](docs/PROVENANCE.md),
and `nvda-web capabilities`. It is not a substitute for testing with NVDA and with people who use it.

## Layout

| Package | Purpose |
| --- | --- |
| `internal/browser` | Chromium over CDP: snapshots and real input |
| `internal/ax` | The snapshot, as plain data |
| `internal/ia2` | What Chromium would expose to NVDA on Windows |
| `internal/nvda/...` | The port of NVDA |
| `internal/engine` | A session; shared by the CLI and the MCP server |
| `internal/audit`, `internal/report` | Checks and output formats |

`go test ./...` runs everything against a real browser in about two minutes.

## Licence

GPL-3.0-or-later. See [LICENSE](LICENSE) and [NOTICE](NOTICE). Not affiliated with or endorsed by NV Access.
