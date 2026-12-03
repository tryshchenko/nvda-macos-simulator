# Measured compatibility

Measured on macOS with Chrome 158.0.8127.107. Nothing here claims equivalence with NVDA.
There has been no differential run against real NVDA on Windows.

| Corpus | Result |
| --- | --- |
| NVDA's Chrome system tests (55 tests, 258 expectations) | 224 pass, 11 fail, 23 unsupported; 44 tests pass completely |
| Chromium's Windows accessibility dumps (400 pages) | 307 match, 93 differ |

Reproduce with:

```
go test ./internal/engine -run Corpus -v
go test ./internal/ia2 -run Goldens -v
```

Each suite has a `baseline` file listing what passes. A test fails if any of those stop passing.
After an intended change, add `-update`, and review the diff of the baseline. `-show=NAME` prints one
case in detail.

## Why the rest of NVDA's expectations do not pass

- **Unsupported (23).** Same-style navigation, language reporting and native selection mode are not ported.
- **Failed, image descriptions (6).** Chrome adds "To get missing image descriptions, open the context menu" on Windows. CDP does not expose it, and it says nothing about the page.
- **Failed, word movement (4).** In rich text, macOS and Linux stop at the end of a word where Windows stops at the start of the next one, so later steps of the same test start from a different place.

- **Failed, say all (1).** NVDA splits its reading by sentence, this port by line.

47 of the 224 passes differ from NVDA's output only in how its audio layer spells symbols, such as "B2"
and "B 2", or "+" and "plus". The comparison is `sameSpeech` in `internal/engine/corpus_test.go`.

## Why the rest of Chromium's dumps do not match

Many describe states that need a script or an open native popup, depend on the US locale (date
fields), test features behind flags, or include the image description text above. The test compares
role, nesting, name, states, hypertext and every object attribute that NVDA reads.
