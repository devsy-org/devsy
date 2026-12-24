package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"

	devsy "github.com/devsy-org/devsy/sdk/go"
)

func main() {
	source := flag.String("source", ".", "repository URL, folder or image:<ref>")
	name := flag.String("name", "sdk-quickstart", "workspace name")
	provider := flag.String("provider", "", "provider to create the workspace with")
	flag.Parse()
	if err := run(context.Background(), *source, *name, *provider); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, source, name, provider string) (err error) {
	client, err := devsy.New(devsy.Options{})
	if err != nil {
		return err
	}
	workspace, err := client.Create(ctx, devsy.CreateOptions{
		Name:     name,
		Source:   source,
		Provider: provider,
		Log:      os.Stderr,
	})
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, client.Delete(ctx, name, devsy.DeleteOptions{}))
	}()
	log.Printf("ready: %s in %s as %s", workspace.Name, workspace.Folder, workspace.User)

	return client.Exec(ctx, name, devsy.Command{
		Args:   []string{"ls", "-la"},
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	})
}
