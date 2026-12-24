package redact

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestWalkJSONTokensMatchesTheDecoder(t *testing.T) {
	t.Parallel()
	docs := []string{
		`{"a":[1,2.5e3,-0,true,false,null,"x\"y","\u00e9\n"],"b":{"c":{}},"d":[]}`,
		" [ 1 , \"a,b:c\" ,\t{ \"k\" : \"v\" } ]\n",
		`"top level string"`, `12345`, `null`,
		`["\\","\"","a\\\\"]`,
		"[\"\xff\xfe\",\"\u2028\"]",
	}
	for _, doc := range docs {
		var want []string
		decoder := json.NewDecoder(strings.NewReader(doc))
		decoder.UseNumber()
		for {
			token, err := decoder.Token()
			if err != nil {
				break
			}
			if token == nil {
				token = "null"
			}
			want = append(want, fmt.Sprint(token))
		}
		var got []string
		walkJSONTokens(doc, func(start, end int) bool {
			token := doc[start:end]
			if token[0] == '"' {
				token = jsonTokenString(token)
			}
			got = append(got, token)
			return true
		})
		if !slices.Equal(got, want) {
			t.Errorf("%q: tokens %q, decoder %q", doc, got, want)
		}
	}
}
