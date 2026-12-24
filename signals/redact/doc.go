// Package redact masks credentials in log text, JSON documents and structured logs.
//
// # Threat model
//
// Accidental logging. A caller logs a value it did not mean to expose, such as
// a header, a URL with userinfo, an environment value or a token pasted into a
// message. The package does not defend against a caller that encodes a secret
// on purpose, and it does not authenticate or classify the data it is given.
//
// # Uncoverable shape
//
// A bare value has no key, scheme, prefix or registered value, so nothing
// distinguishes it from ordinary output. Three shapes are known:
//
//   - A: a quoted string alone on its line in a one-element array.
//   - B: a quoted string alone on its line after a "[" that never closes.
//   - E: a multi-line object whose key is not a credential word and whose
//     quoted value sits on the next line.
//
// Masking them would mask every string list and every JSON value. Register
// the value with Options.Values to mask it.
//
// Matching is ASCII only. Keywords and header names fold the 26 ASCII letters
// and nothing else, so no input takes a Unicode folding path.
//
// # Credential words
//
// One table, fixtures/redact/credential_words.json, decides which names are
// credentials. Case and the separators - _ . and
// space are dropped from the name and the words. A name that contains a word
// (PASSWORD, TOKEN, SECRET, API_KEY, AUTHORIZATION, COOKIE, SESSION_TOKEN and
// the rest of the table) or equals AUTH is a credential. session_id, session
// and author are not. PSK is a short word that ordinary names contain, so the
// table lists it as a segment word: it matches only as a whole segment of the
// name or the end of one, ignoring case and digits at the end of the segment,
// split at the separators alone and then also at camelCase boundaries (psk, pSk,
// psk2, svc_psk_x, wifiPsk, WIFIPSK), and not in https_keepalive, maps_keys or
// jumpskip. PRE_SHARED_KEY is an ordinary word: preSharedKey and preshared-key
// match. The other words match anywhere in the name, so ssh_keygen and
// sshKeyPath are masked with ssh_key_data and SSH_KEY_PASSPHRASE, which must be.
//
// Environment names also match when a segment equals AUTH, ignoring case.
// Segments split on non-ASCII-alphanumeric characters, not at camelCase
// boundaries. GITHUB_AUTH and AUTH_USER match. GitHubAuth and AUTHOR do not.
//
// Names that match the credential table register values of at least 4 bytes.
// Names that match only the AUTH segment rule register values of at least 8
// bytes. FromEntries also registers ordinary variables of at least 8 bytes.
// Whole true and false values are skipped, ignoring case. The other on/off
// switches are shorter than either minimum. Options.Values registers from 1
// byte and does not filter switches.
//
// Environment values are registered as supplied. Surrounding quotes and
// trailing carriage returns are not trimmed. A multi-line value registers
// as one value, without registering the individual lines. Registered
// values match as substrings, so a short number or common word from a
// credential variable can mask parts of unrelated text.
//
// # Free text without a key
//
// Three rules mask a value that follows no credential key:
//
//   - --flag value or -flag value (one dash at the start of a word, then a
//     letter) for any credential word, and for the flag words pass and pwd,
//     which are listed under "flags" in the table. --pass=value and
//     --pwd=value are masked too. A lone -p is not a flag word. As a key or a variable name those two are
//     ordinary (PWD is the working directory).
//   - The "secret set" rule masks the value of a --value flag that follows
//     the command words on the same line, as "--value V" or "--value=V".
//     The command words and flag ignore ASCII case. This rule ignores other
//     --value flags and the positional form "secret set NAME V", which also
//     matches prose. Other rules can still mask those values.
//   - The word token, in any case, masks the next value when it is 8 bytes or
//     more and holds both a letter and a digit. A value in single or double
//     quotes is checked without its quotes. An escaped quote does not end the
//     value. An unescaped closing quote, a line break, or an incomplete escape
//     ends it.
//     A date or time stamp (four digits and a dash or slash at the
//     start, or an RFC 3339 time) is not masked. Short, digit-only or
//     letter-only text such as "token provider", "token 12345678" and "token
//     2024-11-25T10:00:00Z" stays readable.
//
// -p is deliberately not masked: it is a port in ssh and docker and a parents
// option in mkdir.
//
// # Token shapes
//
// A hand-written scanner finds GitHub tokens, JWTs, AWS access key ids,
// private key blocks and Bearer or Basic header values with no registry.
// FindTokens reports the byte ranges of the shapes the scanner finds, without
// the Bearer and Basic values, which the text rules read. The ranges are the
// ones Redact masks for the shapes, in order and without overlap. The shapes are
// stable across patch releases; a new shape is added only in a minor release,
// with entries in fixtures/redact/token_shapes.json.
//
// A private key block runs from a BEGIN line to an END line. The labels are
// matched anywhere in a line, not only at its start, as the text scanner
// matches every other shape: text before BEGIN on its line is kept, and text
// after END on its line is kept. A marker is four or more dashes, optional
// whitespace, BEGIN or END in any case, whitespace, a label and four or more
// dashes. Whitespace here means space, tab, vertical tab and form feed.
// Label comparison ignores ASCII case and treats runs of whitespace as one
// space. A label may not cross a line break.
// A BEGIN marker normally needs the words PRIVATE KEY in the label, as in
// RSA PRIVATE KEY, SSH2 ENCRYPTED PRIVATE KEY or PGP PRIVATE KEY BLOCK.
// When a BEGIN candidate exceeds the 64 KiB label limit, it opens a block
// even without those words or closing dashes. No END label closes that block.
// Otherwise the first END with the same label closes the block, even
// if the block contains a nested BEGIN with that label. An END with another
// label is body and is masked. A nested BEGIN does not restart the block.
// Everything between the two lines is body, including the armor headers
// (Version:, Comment:), the blank line and the = checksum line of a PGP block.
// PGP PUBLIC KEY BLOCK, PGP SIGNATURE, PGP MESSAGE, any other armor, public
// keys and certificates are not masked. Redact masks a block, from BEGIN
// through END, as one mask; a block with no END line is masked to the end of
// the text.
//
// A member masker masks the value under any credential-word key in
// JSON-looking text, byte by byte:
// strings, escapes, nested arrays and objects, and bare values. A key is read
// with its JSON escapes decoded (\u0070assword is password), by the same
// decoder that the scan of fragments uses, so a name masks however it is
// spelled and wherever its value sits. It holds at most 2*384+2 bytes and
// never a line, and a key is not a candidate when its decoded name is over 64
// bytes, or its raw form is over 64 bytes without an escape and over
// 384 with one.
//
// # Streams
//
// The package has no exported stream API. The chunk stream in stream.go is
// internal and not reachable from outside the package. It joins the member
// masker and the record rules, and each order in which one stage reads the
// other's output has left a hole. It is exported only when both stages read
// the original bytes and a record is masked whole wherever either one fires.
//
// A record is a line or a bracket-led JSON value that may span lines. The
// stream masks records over 64 KiB, records nested deeper than 128 levels,
// and malformed JSON records that break inside a value or array. A masked
// malformed record runs through the end of the line where it breaks. A stray
// "[" or "{" that never forms a record does not count toward the next line's
// limit. If a physical line inside a grouped record still needs a mask, the
// stream masks the whole group.
// The internal diagnostic mode also masks folded header continuations.
// The ordinary stream does not join header lines.
//
// A private key BEGIN that has not been closed on its line starts a block,
// even when escaped in a complete JSON line. The stream masks each body
// line, including blank lines, through a matching END. An overlong line
// still participates: the matchers keep only their current and open labels,
// up to 64 KiB per label, instead of the line. Brackets inside the body do
// not extend a JSON record. If decoding or masking the whole END line
// makes the boundary of a safe suffix uncertain, the stream masks the line.
//
// Without an END, the stream masks through the first body line that brings
// the total to at least 64 KiB, line endings included. It then writes a
// marker and applies ordinary redaction to subsequent lines. Private key
// body bytes after the cap may pass. Flush marks an open block as
// unterminated if it has not reached the cap. Neither marker splits a CRLF.
// Unlike the stream, Redact masks the whole block as one mask without a cap.
//
// The member masker can hide a BEGIN or END and change the byte totals.
// The record and private key limits count its output, not the original bytes.
//
// # Values
//
// The internal value walker uses a 64 KiB input budget, a 64 KiB JSON
// output budget and a depth limit of 32. It copies known scalar and
// composite kinds without calling Error, String, MarshalJSON or LogValue
// on caller types. Active cycles are replaced with type placeholders.
// Oversized values are replaced in full by a typed truncation marker.
// Caller-supplied strings remain strings even if their text matches the
// marker. If no safe replacement can be rendered, the walker signals
// omission.
//
// # Slog handler
//
// NewHandler redacts record messages with Redact, and redacts group names,
// attribute keys and values before calling the wrapped handler. A credential
// group masks its descendant values. String, key and composite encoding stays
// within the value budget. An attribute with no safe name or value is omitted.
//
// Each record and each chain of With calls gets 16,384 nodes. Every attribute
// or group costs a node, and each LogValue step after the first costs another.
// A panic in LogValue becomes fixed text. A walk that runs out stops before
// resolving more values and emits at most one remainder marker. Within a
// record, inline groups have a depth limit of 32. WithGroup uses the same
// depth limit and counts toward the With chain budget. Branching from a parent
// handler copies its remaining chain budget.
//
// # Budgets
//
// Redact accepts inputs through 1 MiB as before. Larger inputs with no
// registered values use bounded batches only for plain lines up to 64 KiB
// containing ASCII letters, digits, spaces, and tabs. Batches end at a line
// break or the end of the input. Other large inputs, including JSON documents
// and scalars, quoted text, private key blocks, and overlong lines, return one
// mask. The same applies if folded header processing is enabled, the mask
// exceeds 64 bytes, or the batched output would exceed the input size.
// RedactField applies the same bound before checking a non-credential field
// for registered values.
//
// SanitizeJSON reads at most 256 KiB. Input over that size, a document with
// more than 65,536 values (commas, brackets and braces outside strings), more
// than 16,384 object members (colons outside strings) or one nested deeper than
// 256 levels is not decoded. Each limit comes back as its own fixed string,
// which differs from the mask and from the others and holds nothing of the
// input, not a key, a count or an offset: over 256 KiB
// "[value withheld: over 256 KiB sanitize limit]", over 65,536 values
// "[value withheld: over 65,536 values sanitize limit]", over 16,384 members
// "[value withheld: over 16,384 members sanitize limit]" and deeper than 256
// levels "[value withheld: over 256 levels sanitize limit]". A document at a
// limit is processed. The size check comes first and costs a length check; one
// pass over the bytes then reports the first limit it crosses, reading left
// to right, with depth before values when one byte crosses both. Invalid JSON
// comes back as the mask. Core calls
// SanitizeJSON once, on the JSON of one logged value; the slog handler does not
// call it. Allocation of the largest input each limit allows, in MiB, with no
// registered values and with 20,000, measured with the
// long-mask size check. Later changes only remove work on the
// short-mask path:
//
//	shape (input bytes)                    Go 1.27.4      Go 1.23.12
//	object, 5-byte keys (163,841)          17.0 / 17.0    24.8 / 24.7
//	object, string values (196,609)        17.5 / 17.5    25.2 / 25.2
//	object, 10-byte keys (245,761)         16.2 / 16.2    11.0 / 11.0
//	nested objects (131,073)               14.1 / 14.0    12.0 / 12.0
//	array of small objects (131,067)       15.4 / 15.4    15.1 / 15.1
//	array of strings (262,141)             13.9 / 13.9    11.0 / 11.0
//	dense array (131,073)                  12.2 / 12.2     8.9 /  8.9
//	{"token":0} members (196,599)          23.2 / 23.2    18.2 / 18.2
//	string of < (262,144)                  14.4 / 22.1    17.0 / 24.8
//	string of &<> (262,142)                14.4 / 29.0    17.0 / 24.8
//
// Each figure is the largest of five runs, because one input allocated 15.3,
// 22.1 and 29.0 MiB in three runs, at a load average of 3 on 12 CPUs. The table
// was measured at a load average of about 4 on 12 CPUs, and its worst figure is
// 29.0 MiB, a string of &<> with 20,000 registered values on Go 1.27.4. A
// sweep over masks of 1 byte to 12 MiB with the check
// measured larger figures for the two strings with 20,000 registered values:
// 32.9 MiB on Go 1.27.4 (masks of 8 KiB, 65,536 bytes and 12 MiB) and 37.9 MiB
// on Go 1.23.12 (masks of 9, 65,536 and 65,537 bytes), each the largest of five
// runs. An earlier measurement found 35.3 MiB on Go 1.23.12. No figure here is
// a bound: the same input allocates between 22 and 38 MiB from run to run. The
// shapes of the table stay under 64 MiB, but a call may allocate more: see the
// bound below. Bytes for each input byte depend on the mask and
// the shape, and no fixed factor holds for every mask: the {"token":0} members
// cost 122 bytes per input byte at a 1-byte mask and 202 at a 100-byte mask on
// Go 1.27.4 (148 on Go 1.23.12), and fall to 46 once the mask is 8 KiB or more,
// because the output is then withheld. The most measured on the other shapes is
// 164 (Go 1.27.4, an array after a BEGIN string, 1000-byte mask). These byte
// figures were measured with the check. The next two
// figures were measured before it and not again. With a 1 MiB cap and
// 32,768 members the same shapes took 73 MiB (object) and 136.5 MiB (string of
// < with 20,000 values) on Go 1.23.12. CPU for 256 KiB of < or &<> with 20,000
// registered values is 56 to 86 ms per call (worst of five, load average 20,
// both toolchains) before the check; with it, it was 48 to 53 ms
// (load about 4), and a slower figure seen on a loaded machine did not repeat.
//
// The rendered output of one call is capped at 4 MiB, counted as json.Marshal
// writes it: a mask of < takes six bytes per character, and brackets, commas,
// colons, keys and aliases count too. A call that would pass the cap returns
// "[value withheld: output over 4 MiB sanitize limit]" before the output is
// built, and the text entry points and the streams write that marker in place
// of the document, so no input erases a record. The private key block pass,
// the masks of values, keys and numbers and the strings are charged as they are
// produced. A string is redacted with a mask of 64 bytes or less as it comes
// and its output is charged; with a longer mask it is redacted first with a
// probe mask that is not in the string, to count what the real mask would add.
// When the output holds the probe
// bytes, which a normalized document can hold without a mask, a second
// redaction with a probe one byte longer counts the masks from the difference
// of the two lengths. A mask over 64 KiB is never written: a call
// that would write it returns the marker, and no copy of the mask is made. With
// such a mask the largest shape, string values in an object of 196,609 bytes,
// allocates 29.7 MiB on Go 1.27.4 and 46.1 MiB on Go 1.23.12. The mask is
// operator configuration, not input from a log.
//
// No call allocation figure is guaranteed. A search over shapes (strings and
// objects of masked words, escaped and plain, with and without a second string
// of escapes), masks of 1 to 65,537 bytes and 0 or 20,000 registered values
// found the most at one shape: a string of 262,142 bytes of \u0001password=x
// with a mask of 250 bytes and 20,000 values. It allocated 131 MiB on Go
// 1.23.12 and 79.1 MiB on Go 1.27.4 (largest of 12 runs), measured before the
// long-mask size check. With the check, one run allocated 147.7 MiB on
// Go 1.23.12, and the median of five runs after a warm-up was at most 123.6
// MiB over six repeats. The same input
// allocated 56 to 131 MiB in different runs on Go 1.23.12; a collection that
// empties the encoder's buffer pool is a likely cause, and it was not
// confirmed. A heap profile of one cold call of that shape gave 76 MiB on Go
// 1.27.4 and 85 MiB on Go 1.23.12, so the profile did not reproduce the 131 MiB
// figure. The 150 MiB figure in the code is the 147.7 MiB single-run maximum
// plus about 2%. It is a limit that a test of four shapes checks against the
// median of five runs, not a guarantee, and the search is not exhaustive.
//
// A string that holds a JSON document is redacted as that document, and a
// string in it may hold another, so one input can nest 4 or more levels of
// string encoding inside 256 KiB. The check of a string used to redact it
// three more times, and each redaction redacted the documents nested in it by
// the same rule, so the work multiplied with every level. A string of 20,000
// words of password=x in {"k":...}, wrapped in 4 levels of string encoding
// (220,098 bytes), with a mask of 9 bytes of < and one registered value,
// allocated 702.7 MiB in 1.6 s on Go 1.27.4 and 753.7 MiB in 2.4 s on Go
// 1.23.12, largest of five runs, and 3 levels allocated 339.3 and 393.5 MiB.
// Now the redactions that only measure, and the string a check has bounded,
// redact the documents nested in them as they come, and a mask of 64 bytes or
// less is not checked first. The same input allocates 117.5 MiB in 0.25 s on
// Go 1.27.4 and 176.2 MiB in 0.24 s on Go 1.23.12, 3 levels 82.5 and 115.1
// MiB. A mask of one quote or one backslash, 4 levels, went from 520.1 and
// 516.5 MiB to 26.4 and 32.2 MiB, and a mask of <>& with a registry of a
// quote, U+2028 and an invalid byte from 629.0 and 664.5 MiB to 58.9 and 83.0
// MiB. A search over levels 1 to 4, three shapes of document (a string of
// masked words, eight members, a string sized to about 3 MB of masks), masks
// of 1 to 65,536 bytes of <, a quote, a backslash, M, U+2028 and & and of <>&,
// and 0, 1, 3 or 20,000 registered values found at most 128.7 MiB on Go 1.27.4
// and 167.6 MiB on Go 1.23.12 (one run per shape). Two runs of five of the
// shape above on Go 1.23.12 gave a largest of 176.2 and 198.2 MiB for 4
// levels, so the figure varies by 15% with the collector. The cost still grows
// with the levels, because the output grows as each level escapes the masks
// again.
//
// A second search used the largest input SanitizeJSON takes, exactly 262,144
// bytes: {"k":"<2,754 x password=x ><z padding>","note":"pad \u0021 tail"}
// wrapped in 1 to 4 rounds of string encoding, with masks of 63, 64 and 65
// bytes of < and of a quote, and a registry of "!" (a probe byte) or of
// SECRETVAL1 (not one). The largest of 25 passes (5 runs of 5) at 4 levels was
// 292.7 MiB on Go 1.23.12 and 201.3 MiB on Go 1.27.4, both for 65 bytes of <
// and the registry "!"; 63 and 64 bytes of < gave 204.5 to 213.9 MiB on Go
// 1.23.12 and 129.3 to 131.7 MiB on Go 1.27.4, and the masks of a quote gave
// 65.4 to 91.8 MiB at 4 levels on both. The 322 MiB figure in the code is the
// 292.7 MiB maximum plus 10%, rounded up. No figure in this paragraph is a
// bound: the figure is what two searches found, a test checks it, and neither
// search is exhaustive.
//
// The two searches above call SanitizeJSON, whose input limit is 256 KiB.
// One-shot Redact and non-credential RedactField values use the existing
// scanner paths through 1 MiB. Above that size they use bounded plain-text
// batches or return one mask. This example was about 1 MiB: a JSON string
// of 43,690 words of "lorem ipsum " (the most that fits), with one
// registered value, wrapped in 17 rounds of json.Marshal: 1,048,566 bytes,
// which Redact returns unchanged. With masks of 63, 64 and 65 bytes of <,
// one-shot Redact allocated 164.6, 164.7 and 166.1 MiB on Go 1.27.4 and 169.8,
// 167.0 and 172.5 MiB on Go 1.23.12 (largest of five runs), about 160 times
// the input, in 0.4 to 1 s. Before a checked string reused its probe output,
// the 65-byte mask allocated 308.7 MiB on Go 1.27.4 and 318.0 MiB on Go
// 1.23.12, about 300 times the input, in 0.8 to 0.9 s. These figures belong to
// Redact on an input of about 1 MiB, and not to SanitizeJSON, whose input limit
// is 256 KiB; they are measurements of one shape, not bounds. The figure for
// SanitizeJSON stays the 322 MiB one above.
//
// The charge for the output budget counts 6 bytes for each invalid UTF-8
// byte, the length of the \ufffd escape. Go 1.23.12 writes that escape from
// json.Marshal, but Go 1.27.4 writes the raw U+FFFD, 3 bytes, so on Go 1.27.4
// the budget can withhold a document that would fit under the 4 MiB cap. That
// happens only near the cap, and the charge is the conservative one.
//
// The cost follows the rendered output, which is capped at 4 MiB (here a mask
// every 17 bytes), not the input. The profile counts these passes over the
// redacted string for that shape: the probe redaction that fits makes with a
// short mask, the redaction with the real mask (one allocation for the result),
// the quoted and the JSON forms that the check for registered values builds of
// that result, the encoding of the whole document, three string copies of that
// encoding, and the second encoding that checks the unescaped form. That is
// seven passes, and the encoders grow their buffers by doubling, so one cold
// call allocated about 18 to 20 times the 4.2 MiB result string. The same shape
// allocated 147.5 MiB on Go 1.23.12 and 93.8 MiB on Go 1.27.4 before the
// redacted string was built in one allocation.
//
// Allocation at long masks, largest of five runs on Go 1.27.4 / Go 1.23.12, in
// MiB. The first, second and sixth figures were measured with the
// long-mask size check; the others were measured before it:
// an array of 65,001 values after a BEGIN string, 1000-byte mask, 20.4 / 20.3
// (withheld); 16,000 members after a
// BEGIN string, 1000-byte mask, 20.5 / 20.3 (withheld); 9,000 registered
// strings, 8 KiB mask, 2.1 / 1.9 (withheld); one string of 25,000 key=value
// pairs, 8 KiB mask, 5.9 / 5.5 (withheld); fifty strings of 300 pairs each, 8
// KiB mask, 13.4 / 13.3 (withheld); the same array after a BEGIN string with
// the default mask, 17.3 / 14.0; a late registered hit after a dash word,
// default mask, 13.3 / 10.0. A short document with a credential member or a
// BEGIN string allocates 0.2 MiB or less at masks of 1 byte, 1000 bytes, 8 KiB,
// 1 MiB and 12 MiB, with and without 20,000 registered values, on both
// toolchains. Building a registry of 2,000 values of 200 random bytes each,
// once in New, allocated 3,279 MiB in 3.2 s on Go 1.27.4 and 3,562 MiB in 3.5 s
// on Go 1.23.12 (largest of five runs, measured with the long-mask
// size check, load about 4); the memory the registry keeps was not
// measured.
//
// # Known limits
//
// These inputs are not masked or not matched today. Each entry names the input and
// the entry points it affects; remove an entry when its follow-up lands.
//
//   - Registered values. Raw text matching covers literals, escaped forms
//     produced by Go string quoting and JSON encoding, and percent forms
//     from url.QueryEscape, url.PathEscape and JavaScript encodeURIComponent.
//     Percent escape hex digits may be mixed case. Other percent-escaping
//     schemes are not covered.
//     Base64 matching covers both alphabets, with and without padding, and the
//     stable characters at each of the three byte alignments. Derived percent
//     and base64 patterns shorter than 4 bytes are skipped, so short values
//     may not match at every alignment. Raw text matching does not cover
//     arbitrary Unicode escapes, HTML escaping, decimal byte lists or
//     repeated base64 encoding.
//   - Unquoted keys. The rule that extends a mask past an early closing
//     quote in a member value requires a quoted key.
//   - Token shapes. Except for key blocks, a shape needs an ASCII word
//     boundary. A letter, digit or underscore attached before it prevents
//     a shape match, although registered-value matching can still mask it.
//     The JWT shape does not include padding bytes in its match.
//   - age and PuTTY keys. `AGE-SECRET-KEY-1...` lines and the body lines of a
//     `PuTTY-User-Key-File-3` file (`Private-Lines: 1` and the lines after it) are
//     not masked in any entry point; only BEGIN ... PRIVATE KEY blocks are.
//   - Registered value build cost. Building a Redactor from 2,000 values of 200 random
//     bytes allocated 3,279 MiB in 3.2 s on Go 1.27.4 and 3,562 MiB in 3.5 s on Go
//     1.23.12 (largest of five runs, measured when this entry was written,
//     load about 4); the memory it keeps was not measured. New does not refuse a
//     large registry, so the caller must bound it. A cap on total registered bytes
//     needs a choice between failing New and dropping values, so it is not built.
//   - Percent matcher overlap. The matcher for mixed-case percent escapes enumerates
//     overlapping outputs. Measured on a 192 KiB mixed-case percent input, 64, 256 and
//     1,024 nested slash registrations took 20, 64 and 216 ms, so cost grows linearly
//     with the number of registrations.
package redact
