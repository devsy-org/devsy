package redact

import (
	"testing"
)

// Text around a closing quote, quote, bracket or comma right after Bearer or
// Basic, with and without a token after it: the scanner and the regex
// reference must read each the same way.
func TestScanMatchesRegexAroundABearerOrBasicThatEndsAQuote(t *testing.T) {
	t.Parallel()
	const basic = "Zm9vOmJhcg=="
	closers := []string{`"`, `'`, `]`, `}`, `)`, `,`, `;`, `":`, `':`, `": `, `",`, `"]`}
	var cases []string
	for _, word := range []string{testBearer, "BeArer", "Basic", "bAsIc"} {
		for _, closer := range closers {
			cases = append(cases,
				word+closer, word+closer+" hunter2canary", word+closer+basic,
				`x:" `+word+closer+`0`, `x:' `+word+closer+`0`, `x:" `+word+`":0`,
				word+`:" `+word+`":0`, word+`:' `+word+`':0`, word+`:" `+word+`",0`,
				word+`:" `+word+`"]`, `"`+word+`":hunter2canary`, `"`+word+`" : hunter2canary`)
		}
	}
	cases = append(
		cases,
		"BeArer:\" BeArer\":0",
		`token:"api key":hunter2canary`,
		`token:'api key':hunter2canary`,
	)
	for _, text := range cases {
		compareScanToRegex(t, text)
	}
}
