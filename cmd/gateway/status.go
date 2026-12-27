package gateway

import (
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

type statusCmd struct{ base }

func newStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &statusCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   "status",
		Short: "Show the listener settings and what the worker reports",
		Long: `Show the saved settings next to the live state of the worker. "enabled" is the
saved choice; "worker.state" is what the worker says it is doing, which is what
decides whether clients can connect.`,
		Args:        cobra.NoArgs,
		Annotations: telemetry.SkipInUIAnnotation(),
		RunE:        func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
}

// WorkerView is the stable output form of the worker state.
type WorkerView struct {
	State             string `json:"state"`
	ListenAddress     string `json:"listenAddress,omitempty"`
	AppliedGeneration uint64 `json:"appliedGeneration"`
	StartedAt         string `json:"startedAt,omitempty"`
	Error             string `json:"error,omitempty"`
}

// StatusView is the stable output form of `gateway status`.
type StatusView struct {
	Configured bool         `json:"configured"`
	Gateway    *GatewayView `json:"gateway,omitempty"`
	Worker     WorkerView   `json:"worker"`
	// HostKeyFingerprint is set once the gateway has a host key.
	HostKeyFingerprint string `json:"hostKeyFingerprint,omitempty"`
}

func workerView(info *gateway.WorkerInfo) WorkerView {
	v := WorkerView{
		State: string(info.Status), ListenAddress: info.ListenAddress,
		AppliedGeneration: info.AppliedGeneration, Error: info.Error,
	}
	if !info.StartedAt.IsZero() {
		v.StartedAt = info.StartedAt.Format(time.RFC3339)
	}

	return v
}

func (c *statusCmd) run(cmd *cobra.Command) error {
	ctl, err := c.configuredController()
	if err != nil {
		return err
	}
	if ctl == nil {
		view := StatusView{Worker: WorkerView{State: "stopped"}}

		return c.render(cmd, view, func(w io.Writer) { printStatus(w, view) })
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	st, err := ctl.Status(ctx)
	if err != nil {
		return err
	}
	view := buildStatusView(st)
	if hk, herr := ctl.Store.ExistingHostKeyInfo(); herr == nil {
		view.HostKeyFingerprint = hk.Fingerprint
	}

	return c.render(cmd, view, func(w io.Writer) { printStatus(w, view) })
}

func buildStatusView(st gateway.StatusInfo) StatusView {
	view := StatusView{Configured: st.Configured, Worker: stoppedWorker(st)}
	if st.Policy != nil {
		gv := gatewayView(st.Policy)
		view.Gateway = &gv
	}
	switch {
	case st.Worker != nil:
		view.Worker = workerView(st.Worker)
	case st.Alive:
		view.Worker = WorkerView{
			State: "unreachable",
			Error: "the worker holds its lock but does not answer",
		}
	}

	return view
}

// stoppedWorker reports a worker that is not running, keeping a bind failure
// the last worker recorded visible.
func stoppedWorker(st gateway.StatusInfo) WorkerView {
	if st.Persisted != nil && st.Persisted.Status == gateway.WorkerBindFailed {
		return WorkerView{State: string(gateway.WorkerBindFailed), Error: st.Persisted.Error}
	}

	return WorkerView{State: "stopped"}
}

func printStatus(w io.Writer, v StatusView) {
	if !v.Configured {
		_, _ = fmt.Fprintln(w, "The gateway is not configured. Run: devsy gateway configure")

		return
	}
	g := v.Gateway
	_, _ = fmt.Fprintf(w, "Saved listen address: %s\n", g.ListenAddress)
	_, _ = fmt.Fprintf(w, "Saved choice: enabled=%t\n", g.Enabled)
	_, _ = fmt.Fprintf(w, "Worker: %s\n", v.Worker.State)
	if v.Worker.ListenAddress != "" {
		_, _ = fmt.Fprintf(w, "Listening on: %s\n", v.Worker.ListenAddress)
	}
	if v.Worker.Error != "" {
		_, _ = fmt.Fprintf(w, "Error: %s\n", v.Worker.Error)
	}
}
