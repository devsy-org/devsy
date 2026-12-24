package config

const WorkspaceAgentName = BinaryName + "-agent"

func WorkspaceAgentFileName(arch string) string {
	return WorkspaceAgentName + "-linux-" + arch + ".bin"
}
