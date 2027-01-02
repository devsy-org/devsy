package mcp

import (
	"context"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/desktopclient"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type desktopInput struct {
	Name string `json:"name" jsonschema:"workspace name"`
}

type desktopClickInput struct {
	Name   string `json:"name"             jsonschema:"workspace name"`
	X      int    `json:"x"                jsonschema:"pixels from the left of the screenshot"`
	Y      int    `json:"y"                jsonschema:"pixels from the top of the screenshot"`
	Button int    `json:"button,omitempty" jsonschema:"1 left (default), 2 middle, 3 right"`
}

type desktopTypeInput struct {
	Name string `json:"name" jsonschema:"workspace name"`
	Text string `json:"text" jsonschema:"text to type into the focused window"`
}

type desktopKeyInput struct {
	Name string   `json:"name" jsonschema:"workspace name"`
	Keys []string `json:"keys" jsonschema:"keys in xdotool syntax, such as Return or ctrl+l"`
}

type desktopOutput struct {
	Done bool `json:"done"`
}

const desktopNeeds = " Needs a workspace started with 'devsy workspace up --desktop'."

func registerDesktopTools(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "desktop_screenshot",
		Annotations: readOnlyTool(),
		Description: "Get a PNG picture of a workspace's virtual desktop." + desktopNeeds,
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in desktopInput,
	) (*sdkmcp.CallToolResult, any, error) {
		picture, err := desktopScreenshot(ctx, g, in.Name)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{
			&sdkmcp.ImageContent{Data: picture, MIMEType: "image/png"},
		}}, nil, nil
	}))

	addDesktopAction(s, g, desktopAction[desktopClickInput]{
		name:        "desktop_click",
		description: "Click at a point on a workspace's virtual desktop.",
		workspace:   func(in desktopClickInput) string { return in.Name },
		act: func(ctx context.Context, c *desktopclient.Client, in desktopClickInput) error {
			if in.Button == 0 {
				in.Button = 1
			}
			return c.Click(ctx, in.X, in.Y, in.Button)
		},
	})
	addDesktopAction(s, g, desktopAction[desktopTypeInput]{
		name:        "desktop_type",
		description: "Type text on a workspace's virtual desktop.",
		workspace:   func(in desktopTypeInput) string { return in.Name },
		act: func(ctx context.Context, c *desktopclient.Client, in desktopTypeInput) error {
			return c.Type(ctx, in.Text)
		},
	})
	addDesktopAction(s, g, desktopAction[desktopKeyInput]{
		name:        "desktop_key",
		description: "Press keys on a workspace's virtual desktop.",
		workspace:   func(in desktopKeyInput) string { return in.Name },
		act: func(ctx context.Context, c *desktopclient.Client, in desktopKeyInput) error {
			return c.Key(ctx, in.Keys...)
		},
	})
}

type desktopAction[In any] struct {
	name        string
	description string
	workspace   func(In) string
	act         func(context.Context, *desktopclient.Client, In) error
}

func addDesktopAction[In any](s *sdkmcp.Server, g *flags.GlobalFlags, action desktopAction[In]) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        action.name,
		Annotations: changingTool(true),
		Description: action.description + desktopNeeds,
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in In,
	) (*sdkmcp.CallToolResult, desktopOutput, error) {
		client, err := findDesktop(g, action.workspace(in))
		if err == nil {
			err = action.act(ctx, client, in)
		}
		if err != nil {
			return errorResult(err), desktopOutput{}, nil
		}
		return nil, desktopOutput{Done: true}, nil
	}))
}

func findDesktop(g *flags.GlobalFlags, name string) (*desktopclient.Client, error) {
	if err := requireField("name", name); err != nil {
		return nil, err
	}
	return desktopclient.Find(g.Context, g.Provider, name)
}

func desktopScreenshot(ctx context.Context, g *flags.GlobalFlags, name string) ([]byte, error) {
	client, err := findDesktop(g, name)
	if err != nil {
		return nil, err
	}
	return client.Screenshot(ctx)
}
