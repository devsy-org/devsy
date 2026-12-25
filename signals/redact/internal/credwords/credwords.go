// Package credwords embeds the credential word table for the redact package.
// The table is copied from fixtures/redact/credential_words.json, which stays
// where other languages read it; a test keeps the two files identical.
package credwords

import _ "embed"

// Table is the credential word table in JSON.
//
//go:embed credential_words.json
var Table []byte
