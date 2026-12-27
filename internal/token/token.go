package token

import (
	"encoding/base64"
	"encoding/json"
)

type Token struct {
	HostKey        string `json:"hostKey,omitempty"`
	AuthorizedKeys string `json:"authorizedKeys,omitempty"`
}

func ParseToken(token string) (*Token, error) {
	decoded, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return nil, err
	}

	t := &Token{}
	err = json.Unmarshal(decoded, t)
	if err != nil {
		return nil, err
	}

	return t, nil
}
