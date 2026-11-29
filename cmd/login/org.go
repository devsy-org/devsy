package login

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/cmd/internal/gatewayerr"
	"github.com/devsy-org/devsy/pkg/platformclient"
)

const maxOrgIDLength = 128

// orgChoice is the result of resolving the organization at login. selected is
// nil when none was chosen.
type orgChoice struct {
	selected *platformclient.Org
	orgs     []platformclient.Org
}

func (c *Cmd) chooseOrg(
	ctx context.Context,
	client *platformclient.Client,
	token string,
) (orgChoice, error) {
	orgs, err := client.ListOrgs(ctx, token)
	if err != nil {
		return orgChoice{}, fmt.Errorf("listing organizations: %w", gatewayerr.Explain(err))
	}
	if err := validateOrgs(orgs); err != nil {
		return orgChoice{}, err
	}
	choice := orgChoice{orgs: orgs}
	if c.Org != "" {
		org, err := matchOrg(orgs, c.Org)
		if err != nil {
			return orgChoice{}, err
		}
		choice.selected = &org
		return choice, nil
	}
	if len(orgs) == 1 {
		choice.selected = &orgs[0]
	}
	return choice, nil
}

// validateOrgs refuses IDs that cannot be stored or told apart. The text of a
// bad ID is not repeated.
func validateOrgs(orgs []platformclient.Org) error {
	seen := make(map[string]bool, len(orgs))
	for _, org := range orgs {
		if org.ID == "" || len(org.ID) > maxOrgIDLength || seen[org.ID] ||
			strings.ContainsFunc(org.ID, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return errors.New("the gateway returned an invalid organization list")
		}
		seen[org.ID] = true
	}
	return nil
}

// matchOrg finds the organization with the given ID, or else the only one with
// the given name.
func matchOrg(orgs []platformclient.Org, selector string) (platformclient.Org, error) {
	for _, org := range orgs {
		if org.ID == selector {
			return org, nil
		}
	}
	var matches []platformclient.Org
	for _, org := range orgs {
		if org.Name == selector {
			matches = append(matches, org)
		}
	}
	switch len(matches) {
	case 0:
		return platformclient.Org{}, fmt.Errorf(
			"organization %q not found among your organizations",
			platformclient.Printable(selector),
		)
	case 1:
		return matches[0], nil
	default:
		return platformclient.Org{}, fmt.Errorf(
			"%d organizations are named %q; pass the organization ID with --org",
			len(matches), platformclient.Printable(selector))
	}
}
