package provider

const (
	SidecarHost = "egress"
	RoutePort   = 3129
)

type Workspace struct {
	Pool    string
	Session string
	Folder  string
}
