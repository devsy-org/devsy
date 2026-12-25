package analytics

func NewNoopClient() Client {
	return &noopClient{}
}

type noopClient struct{}

func (n *noopClient) RecordEvent(Event) {}

func (n *noopClient) Flush() {}
