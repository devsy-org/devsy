package mcp

import sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

func readOnlyTool() *sdkmcp.ToolAnnotations {
	return &sdkmcp.ToolAnnotations{ReadOnlyHint: true}
}

func changingTool(destructive bool) *sdkmcp.ToolAnnotations {
	return &sdkmcp.ToolAnnotations{DestructiveHint: &destructive}
}
