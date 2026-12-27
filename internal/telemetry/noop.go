package telemetry

import "github.com/devsy-org/devsy/pkg/client"

type noopCollector struct{}

func (n *noopCollector) RecordCLI(error)                      {}
func (n *noopCollector) RecordWorkspaceGauge(int)             {}
func (n *noopCollector) SetClient(client.BaseWorkspaceClient) {}

func (n *noopCollector) Flush() {}
