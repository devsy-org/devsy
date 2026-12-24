# Redaction corpus

These language-neutral fixtures use synthetic inputs. Each JSON file in this directory is an array of cases. Go runs them in `redact/corpus_runner_test.go`. The sibling `credential_words.json` and `token_shapes.json` files are checked separately by the existing credential word and token shape tests.

## Case fields

| Field | Meaning |
| --- | --- |
| `name`, `rule` | A name unique within its file, and the rule under test. |
| `mode` | `redact` (default), `diagnostic`, `stream`, `stream_plain`, `token`, `value` or `attr`. |
| `input`, `input_b64`, `generate` | Literal text, standard base64 for binary input, or `prefix` plus `pad` repeated `bytes` times plus `suffix`. Use one form. |
| `registered`, `env` | Explicitly registered values and environment entries. Environment entries are passed in sorted key order. |
| `splits`, `all_splits` | Explicit byte cuts for a stream, plus every single internal cut up to 4,096 bytes or 64 seeded cuts above that size. |
| `must_not_contain`, `must_contain` | Forbidden canaries and required output substrings. |
| `expect`, `expect_prefix`, `valid_json` | Optional exact output, exact output prefix and JSON validity checks. |
| `expect_input`, `must_appear_once` | Require the expanded input unchanged, or each listed literal exactly once. |
| `value`, `key`, `groups`, `message` | A typed value spec, plus attribute key, enclosing groups and message for `attr`. |

A placeholder has the form `{{function:argument}}`. The harness expands nested placeholders from the inside out. Use placeholders in text inputs, registered values, environment values, checked strings, generated input prefixes and suffixes, and string values in typed specs.

1. `{{canary:tag}}` creates a distinct fake value. `{{stars:n}}` creates `n` asterisks. `{{masklines:n}}` creates `n` lines of `***` followed by LF.
2. `b64`, `b64raw`, `b64u` and `b64uraw` use standard or URL-safe base64, with or without padding.
3. `urlq`, `urlp`, `urlplower` and `goquote` use query escaping, path escaping, path escaping with lowercase hex, and the body of a Go-quoted string.
4. `embed1`, `embed2`, `embedu1` and `embedu2` encode one or two leading `x` bytes, the value and `tail` together. The matching `stable` and `stableu` variants return the encoded portion determined only by the value.
5. `head8` and `tail8` take the first or last eight bytes.

The canary check covers raw text, Go quoting, both JSON HTML escape settings, URL query and path escaping, and padded and unpadded base64 with both alphabets. For seeded cuts, start with a 32-bit state of 1. For each draw, compute `state = state * 1664525 + 1013904223` modulo 2^32, then `offset = state % (len(input) + 1)`.

For JSON `value` and `attr` output, the Go harness also checks each string value, even under repeated member names, and its decoded standard base64 bytes. It checks the base64 substring determined only by the canary at all three byte alignments, even when the surrounding field is not valid base64. URL checks fold hex digits in valid percent escapes only; all other characters stay case-sensitive.

## Fixture provenance

The Go port preserves the historical cases and uses the current Go API for scheme redaction, source-spaced records and encoded value limits. The review corrections below leave all other cases in these files unchanged.

1. `bounds.json` now checks the full recovery output for overflow followed by another record, oversized plain lines and the DSN cut. The retained record case calls the stream with exactly 65,536 bytes and requires byte-for-byte retention.
2. `free_text.json`, `pem_streams.json` and `records.json` now check full Bearer output, unchanged orphan PEM labels, masked lines before a single PEM limit marker, and complete retained or masked records. `url_userinfo.json` requires the whole whitespace-containing userinfo span to be masked in all four modes.
3. `registered_forms.json` uses inputs that actually distinguish padded from unpadded base64 and standard from URL-safe embedded forms. `registered_splits.json` puts both explicit cuts inside the same Unicode escape.
4. `platform.json` pins the two byte-slice masks and the encoded scalar boundary. The `tokens.json` Bearer and Basic cases use the real text rule.

## Modes

`redact` calls `Redact`. `diagnostic` uses the Go test-only folded-header mode. `stream` and `stream_plain` exercise the private diagnostic and plain stream modes. Every chunk plan must match one write of the whole input byte for byte. The test helper also exercises registered values with the private stream implementation. This does not expose a public streaming API or change its constructor restrictions.

`token` replaces the byte ranges returned by `FindTokens` and checks the resulting text. Text rules, such as a complete Authorization field replacement, use `redact` rather than the token scanner.

`value` JSON-encodes the private value walker's result with HTML escaping disabled. `attr` sends a typed value through `NewHandler` with the stock JSON sink. The value spec uses the case input for `string`, `bytes`, `raw_json`, `error` and `stringer`. It can also request a panicking error or typed nil. The `json` field provides the data for `map`, `string_map`, `slice`, `struct` and `http_header`. A spec can add byte fields through `bytes`, or a generated string field through `pad`.

## Boundary cases

The fixtures distinguish the input size from the encoded output size. A plain JSON string uses two bytes for quotes, so 65,534 plain input bytes exactly fill the 65,536-byte value limit. The stream fixtures distinguish retained source spacing from rewritten records. An invalid bracketed record may be masked as a whole while preserving the next line.

The credential word cases cover key, free-text and flag spellings. The PEM cases use synthetic bodies, and the URL cases use synthetic userinfo. A clean fixture should never contain a real credential, private key, account or service endpoint.
