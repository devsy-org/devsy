package credstore

import "time"

// wireCredential is the saved form of a Credential, in the keychain and in the
// file. It holds plain strings, because Credential hides its token and URL when
// it is encoded. Do not change a field, a tag or the order: saved logins must
// keep their bytes.
type wireCredential struct {
	GatewayURL string    `json:"gatewayUrl"`
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expiresAt"`
	UserID     string    `json:"userId,omitempty"`
	OrgID      string    `json:"orgId,omitempty"`
	SavedAt    time.Time `json:"savedAt"`
}

func (c Credential) wire() wireCredential {
	return wireCredential{
		GatewayURL: c.GatewayURL.Reveal(),
		Token:      c.Token.Reveal(),
		ExpiresAt:  c.ExpiresAt,
		UserID:     c.UserID,
		OrgID:      c.OrgID,
		SavedAt:    c.SavedAt,
	}
}

func (w wireCredential) credential() Credential {
	return Credential{
		GatewayURL: NewGatewayURL(w.GatewayURL),
		Token:      NewSecret(w.Token),
		ExpiresAt:  w.ExpiresAt,
		UserID:     w.UserID,
		OrgID:      w.OrgID,
		SavedAt:    w.SavedAt,
	}
}
