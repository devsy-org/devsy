package toolcontract_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd"
	"github.com/devsy-org/devsy/cmd/agent"
	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/internal/workspacewatch"
	"github.com/devsy-org/devsy/pkg/client"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/suite"
)

const broken = "tools depend on this, see internal/toolcontract/contract.yaml"

type ContractSuite struct {
	suite.Suite
	contract toolcontract.Contract
}

func TestContractSuite(t *testing.T) {
	suite.Run(t, new(ContractSuite))
}

func (s *ContractSuite) SetupSuite() {
	contract, err := toolcontract.Load()
	s.Require().NoError(err)
	s.contract = contract
}

func (s *ContractSuite) TestCommandsAndFlags() {
	root, _ := cmd.BuildRoot()
	s.checkFlags("devsy", root.PersistentFlags(), s.contract.GlobalFlags)
	for path, flags := range s.contract.Commands {
		command, rest, err := root.Find(strings.Fields(path))
		s.Require().NoError(err, "devsy %s: %s", path, broken)
		s.Require().Empty(rest, "devsy %s: %s", path, broken)
		s.Require().Equal("devsy "+path, command.CommandPath(), broken)
		s.checkFlags("devsy "+path, command.Flags(), flags)
	}
}

func (s *ContractSuite) TestExitCodes() {
	s.Equal(map[string]int{
		"success":                exitcode.Success,
		"failure":                exitcode.Failure,
		"goalEvidenceMismatch":   exitcode.GoalEvidenceMismatch,
		"goalNotDelivered":       exitcode.GoalNotDelivered,
		"workspaceNotRunning":    exitcode.WorkspaceNotRunning,
		"workspaceNotFound":      exitcode.Retryable,
		"connectionLost":         exitcode.ConnectionLost,
		"buildFailedRecoverable": exitcode.BuildFailedRecoverable,
	}, s.contract.ExitCodes, broken)
}

func (s *ContractSuite) TestErrorsKeepTheirCodeAndExitCode() {
	failures := []error{
		clierr.ErrWorkspaceNotFound,
		clierr.NewWorkspaceNotFound("workspace gone not found"),
		clierr.ErrWorkspaceNotRunning,
		clierr.ErrConnectionLost,
		clierr.Recoverable(errors.New("build failed")),
	}
	for _, failure := range failures {
		code := string(clierr.Classify(failure).Code)
		s.Contains(s.contract.ErrorCodes, code, broken)
		got := cliruntime.ExitCodeForError(failure, cliruntime.MachineMode(true))
		s.Equal(s.contract.ErrorExitCodes[code], got, "%s: %s", code, broken)
	}
}

func (s *ContractSuite) TestErrorCodes() {
	defined := []clierr.Code{
		clierr.CodeUnknown,
		clierr.CodePanic,
		clierr.CodeBuildFailedRecoverable,
		clierr.CodeRateLimited,
		clierr.CodeDockerDaemonUnreachable,
		clierr.CodeCanceled,
		clierr.CodeDeadlineExceeded,
		clierr.CodeUnlockRequired,
		clierr.CodeUnlockFailed,
		clierr.CodeSecretBackendUnavailable,
		clierr.CodeSecretStoreCorrupt,
		clierr.CodeSecretNotFound,
		clierr.CodeWorkspaceNotRunning,
		clierr.CodeConnectionLost,
		clierr.CodeWorkspaceUntrusted,
		clierr.CodeWorkspaceNotFound,
		clierr.CodeVersionListUnsupported,
	}
	codes := make([]string, 0, len(defined))
	for _, code := range defined {
		codes = append(codes, string(code))
	}
	for _, code := range s.contract.ErrorCodes {
		s.True(slices.Contains(codes, code), "error code %s: %s", code, broken)
	}
}

func (s *ContractSuite) TestWorkspaceStates() {
	s.ElementsMatch([]string{
		client.StatusRunning,
		client.StatusStopped,
		client.StatusBusy,
		client.StatusNotFound,
		client.StatusProvisioning,
		client.StatusFailed,
	}, s.contract.WorkspaceStates, broken)
}

func (s *ContractSuite) TestAgentTaskStates() {
	s.ElementsMatch([]agenttask.Status{
		agenttask.StatusRunning,
		agenttask.StatusWaiting,
		agenttask.StatusDone,
		agenttask.StatusFailed,
		agenttask.StatusNoLogin,
		agenttask.StatusStopped,
		agenttask.StatusInterrupted,
	}, statuses(s.contract.AgentTaskStates), broken)
}

func (s *ContractSuite) TestOutputTypesKeepTheirFields() {
	outputs := map[string]any{
		"forkResult":      workspace.ForkResult{},
		"upResult":        devcconfig.ResultEnvelope{},
		"statusLine":      devcconfig.StatusEnvelope{},
		"error":           devcconfig.ErrorEnvelope{},
		"workspaceStatus": client.WorkspaceStatus{},
		"setupVerdict":    workspacelogs.SetupVerdict{Failed: []string{}, Unresolved: []string{}},
		"workspaceListEntry": provider.WorkspaceListEntry{Workspace: &provider.Workspace{
			CreationTimestamp: types.Now(),
			LastUsedTimestamp: types.Now(),
		}},
		"agentInbox":       agent.Inbox{Items: []agent.InboxItem{}, Unreachable: []string{}},
		"inboxItem":        agent.InboxItem{},
		"agentTask":        agent.View{State: &agenttask.State{}},
		"agentReview":      agenttask.Review{State: &agenttask.State{}},
		"deliveryBundle":   goal.DeliveryBundle{},
		"agentVerify":      goal.Verification{Problems: []string{}},
		"watchedWorkspace": workspacewatch.Status{},
	}
	for name, value := range outputs {
		s.NoError(s.contract.CheckOutput(name, s.filled(value)), broken)
	}
}

func (s *ContractSuite) TestDetachedTaskOutput() {
	var stdout bytes.Buffer
	s.Require().NoError(devcconfig.WriteTaskRunJSON(&stdout, "operation-one", "run-one"))
	var result map[string]any
	s.Require().NoError(json.Unmarshal(stdout.Bytes(), &result))
	s.NoError(s.contract.CheckOutput("detachedTask", result), broken)
	s.Equal("task", result["kind"], broken)
	s.Equal("operation-one", result["id"], broken)
	s.Equal("run-one", result["runId"], broken)
}

func statuses(names []string) []agenttask.Status {
	converted := make([]agenttask.Status, 0, len(names))
	for _, name := range names {
		converted = append(converted, agenttask.Status(name))
	}
	return converted
}

func (s *ContractSuite) checkFlags(command string, set *pflag.FlagSet, flags map[string]string) {
	for name, spec := range flags {
		want, err := toolcontract.ParseFlag(spec)
		s.Require().NoError(err)
		flag := set.Lookup(name)
		if !s.NotNil(flag, "%s --%s: %s", command, name, broken) {
			continue
		}
		got := toolcontract.Flag{Type: flag.Value.Type(), Default: flag.DefValue}
		s.Equal(want, got, "%s --%s: %s", command, name, broken)
	}
}

func (s *ContractSuite) filled(value any) map[string]any {
	target := reflect.New(reflect.TypeOf(value))
	target.Elem().Set(reflect.ValueOf(value))
	fill(target.Elem())
	data, err := json.Marshal(target.Interface())
	s.Require().NoError(err)
	var decoded map[string]any
	s.Require().NoError(json.Unmarshal(data, &decoded))
	return decoded
}

func fill(value reflect.Value) {
	switch value.Kind() {
	case reflect.String:
		value.SetString("x")
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Int, reflect.Int64:
		value.SetInt(1)
	case reflect.Pointer:
		fillPointer(value)
	case reflect.Struct:
		fillStruct(value)
	default:
	}
}

func fillPointer(value reflect.Value) {
	if value.IsNil() {
		value.Set(reflect.New(value.Type().Elem()))
	}
	fill(value.Elem())
}

func fillStruct(value reflect.Value) {
	for _, field := range value.Fields() {
		if field.CanSet() {
			fill(field)
		}
	}
}
