package docker

import (
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

const containerInspectCommand = nounContainer + " " + verbInspect

func (s *ProviderSuite) TestListKeepsSurvivorsAfterInspectRace() {
	for _, k := range kinds {
		s.Run(k.noun, func() {
			s.SetupTest()
			session := s.sessionID("a")
			gone := s.d.add(k.name, "gone", labelsFor("a", session))
			live := s.d.add(k.name, "live", labelsFor("a", session))
			s.d.add(k.name, "outside-scope", labelsFor("a-b", s.sessionID("a-b")))
			s.d.loose = true
			s.d.vanishBeforeInspect(k.noun, 0, gone)

			listed := s.list()
			owned, orphans, err := provider.Classify("a", listed)
			s.Require().NoError(err)
			s.Empty(orphans)
			s.Require().Len(listed, 1)
			s.Equal(live, listed[0].UID)
			s.Equal(listed, owned[session])
			s.False(s.d.has(gone))
			s.True(s.d.has(live))
		})
	}
}

func (s *ProviderSuite) TestListOmitsEntireBatchWhenAllVanish() {
	for _, k := range kinds {
		s.Run(k.noun, func() {
			s.SetupTest()
			first := s.d.add(k.name, "first", labelsFor("a", ""))
			second := s.d.add(k.name, "second", labelsFor("a", ""))
			s.d.vanishBeforeInspect(k.noun, 0, first, second)

			s.Empty(s.list())
			var inspected [][]string
			for _, cmd := range s.d.commands() {
				if cmd[0] == k.noun && cmd[1] == verbInspect {
					inspected = append(inspected, cmd[5:])
				}
			}
			s.Equal([][]string{{first, second}, {first}, {second}}, inspected)
		})
	}
}

func (s *ProviderSuite) TestListReturnsIndividualInspectError() {
	ctx := s.T().Context()
	denied := &CommandError{
		Command: containerInspectCommand,
		Stderr:  "permission denied",
		Err:     errInjected,
	}
	gone := s.d.add(kindWorkspace, "gone", labelsFor("a", ""))
	live := s.d.add(kindWorkspace, "live", labelsFor("a", ""))
	s.d.vanishBeforeInspect(nounContainer, 0, gone)
	s.p.docker = runnerFunc(func(args []string) (string, error) {
		if len(args) == 6 && command(args) == containerInspectCommand && args[5] == live {
			return "", denied
		}
		out, err := s.d.Run(ctx, args...)
		return string(out), err
	})
	listed, err := s.p.List(ctx, "a")
	s.ErrorIs(err, denied)
	s.Nil(listed)
	s.True(s.d.has(live))
}

func (s *ProviderSuite) TestListSingleObjectInspectIsNotRetried() {
	ctx := s.T().Context()
	denied := &CommandError{
		Command: containerInspectCommand,
		Stderr:  "permission denied",
		Err:     errInjected,
	}
	live := s.d.add(kindWorkspace, "live", labelsFor("a", ""))
	inspects := 0
	s.p.docker = runnerFunc(func(args []string) (string, error) {
		if command(args) == containerInspectCommand {
			inspects++
			return "", denied
		}
		out, err := s.d.Run(ctx, args...)
		return string(out), err
	})
	listed, err := s.p.List(ctx, "a")
	s.ErrorIs(err, denied)
	s.Nil(listed)
	s.Equal(1, inspects)
	s.True(s.d.has(live))
}

func (s *ProviderSuite) TestListSingleObjectVanishingIsGone() {
	gone := s.d.add(kindWorkspace, "gone", labelsFor("a", ""))
	s.d.vanishBeforeInspect(nounContainer, 0, gone)

	s.Empty(s.list())
	inspects := 0
	for _, cmd := range s.d.commands() {
		if cmd[0] == nounContainer && cmd[1] == verbInspect {
			inspects++
		}
	}
	s.Equal(1, inspects)
}

func (s *ProviderSuite) TestReclaimRemovesSurvivorAfterInspectRace() {
	for _, k := range kinds {
		s.Run(k.noun, func() {
			s.SetupTest()
			session := s.sessionID("a")
			s.spawnLike("a", session)
			gone := s.d.add(k.name, "gone", labelsFor("a", session))
			live := s.d.add(k.name, "survivor", labelsFor("a", session))
			// Let the initial ownership check finish before racing reclaimKinds.
			s.d.vanishBeforeInspect(k.noun, 1, gone)

			s.Require().NoError(s.p.Reclaim(s.T().Context(), "a", session))
			s.False(s.d.has(gone))
			s.False(s.d.has(live))
			s.Empty(s.list())
		})
	}
}

func TestInspectMissingRequiresExactObjectDiagnostic(t *testing.T) {
	id, other := fmt.Sprintf("%064d", 1), fmt.Sprintf("%064d", 2)
	for _, tc := range []struct {
		noun, command, stderr string
		gone                  bool
	}{
		{nounContainer, containerInspectCommand, "Error response from daemon: No such container: " + id, true},
		{nounContainer, containerInspectCommand, "Error: No such object: " + id, true},
		{kindNetwork, "network inspect", "Error response from daemon: network " + id + " not found", true},
		{kindNetwork, "network inspect", "No such network: " + id, true},
		{nounContainer, containerInspectCommand, "No such container: " + other, false},
		{nounContainer, containerInspectCommand, "No such container: " + id + "\npermission denied", false},
		{nounContainer, containerInspectCommand, "No such network: " + id, false},
		{kindNetwork, "network rm", "No such network: " + id, false},
	} {
		err := &CommandError{Command: tc.command, Stderr: tc.stderr, Err: errInjected}
		require.Equal(
			t,
			tc.gone,
			inspectMissing(kind{noun: tc.noun}, id, err),
			"%s: %s",
			tc.command,
			tc.stderr,
		)
	}
}

func TestDecodeInventoryRejectsMissingOrSubstitutedID(t *testing.T) {
	id := fmt.Sprintf("%064d", 1)
	for _, raw := range []string{"", fmt.Sprintf(`{"Id":"%064d"}`, 2)} {
		found, err := decodeInventory(kinds[0], []byte(raw), []string{id})
		require.Error(t, err)
		require.Nil(t, found)
	}
}
