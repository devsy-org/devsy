package localca

import (
	"crypto/tls"
	"sync"
	"time"
)

type Issuer struct {
	Store Store

	mu     sync.Mutex
	signer string
	issued map[string]*tls.Certificate
}

func (i *Issuer) Certificate(domain string) (*tls.Certificate, error) {
	authority, err := i.Store.Load()
	if err != nil {
		return nil, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if signer := authority.Thumbprint(); signer != i.signer {
		i.signer, i.issued = signer, map[string]*tls.Certificate{}
	}
	cert, ok := i.issued[domain]
	if ok && time.Until(cert.Leaf.NotAfter) > renewBefore {
		return cert, nil
	}
	cert, err = authority.Issue(domain)
	if err != nil {
		return nil, err
	}
	i.issued[domain] = cert
	return cert, nil
}
