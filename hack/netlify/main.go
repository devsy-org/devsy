package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

const (
	apiURL     = "https://api.netlify.com/api/v1"
	siteURL    = "https://devsy.sh"
	readyState = "ready"
	cliSource  = "cli"
)

var (
	errUsage    = errors.New("usage: netlify restore [--deploy-id ID]")
	errMissing  = errors.New("NETLIFY_AUTH_TOKEN and NETLIFY_SITE_ID must be set")
	errStatus   = errors.New("unexpected HTTP status")
	errNoDeploy = errors.New("no ready deploy built by Netlify in the last 100")
)

type deploy struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Source    string `json:"deploy_source"`
	CreatedAt string `json:"created_at"`
	Title     string `json:"title"`
}

type restorer struct {
	client *http.Client
	api    string
	site   string
	token  string
	siteID string
	wait   time.Duration
	out    io.Writer
}

func main() {
	r := restorer{
		client: &http.Client{Timeout: time.Minute},
		api:    apiURL,
		site:   siteURL,
		token:  os.Getenv("NETLIFY_AUTH_TOKEN"),
		siteID: os.Getenv("NETLIFY_SITE_ID"),
		wait:   15 * time.Second,
		out:    os.Stdout,
	}
	if err := r.run(context.Background(), os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "::error::%v\n", err)
		os.Exit(1)
	}
}

func (r restorer) run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "restore" {
		return errUsage
	}
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	id := fs.String("deploy-id", "", "deploy to restore; empty picks the last good one")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	return r.restore(ctx, *id)
}

func (r restorer) restore(ctx context.Context, id string) error {
	if r.token == "" || r.siteID == "" {
		return errMissing
	}
	if id == "" {
		found, err := r.lastGoodDeploy(ctx)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(r.out, "found deploy %s from %s: %q\n",
			found.ID, found.CreatedAt, found.Title)
		id = found.ID
	}
	path := "/sites/" + url.PathEscape(r.siteID) + "/deploys/" + url.PathEscape(id) + "/restore"
	if err := r.call(ctx, http.MethodPost, path, nil); err != nil {
		return fmt.Errorf("restore deploy %s: %w", id, err)
	}
	_, _ = fmt.Fprintf(r.out, "restored deploy %s\n", id)
	r.verify(ctx)
	return nil
}

func (r restorer) lastGoodDeploy(ctx context.Context) (deploy, error) {
	var deploys []deploy
	path := "/sites/" + url.PathEscape(r.siteID) + "/deploys?per_page=100"
	if err := r.call(ctx, http.MethodGet, path, &deploys); err != nil {
		return deploy{}, fmt.Errorf("list deploys: %w", err)
	}
	for _, d := range deploys {
		if d.State == readyState && d.Source != cliSource {
			return d, nil
		}
	}
	for _, d := range deploys {
		_, _ = fmt.Fprintf(r.out, "%s state=%s source=%s created=%s\n",
			d.ID, d.State, d.Source, d.CreatedAt)
	}
	return deploy{}, errNoDeploy
}

func (r restorer) call(ctx context.Context, method, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, r.api+path, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%w: %s: %s", errStatus, resp.Status, body)
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

func (r restorer) verify(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(r.wait):
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.site, http.NoBody)
	if err != nil {
		_, _ = fmt.Fprintf(r.out, "::warning::cannot check %s: %v\n", r.site, err)
		return
	}
	resp, err := r.client.Do(req)
	if err != nil {
		_, _ = fmt.Fprintf(r.out, "::warning::cannot reach %s: %v\n", r.site, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(r.out, "::warning::%s returned %s\n", r.site, resp.Status)
		return
	}
	_, _ = fmt.Fprintf(r.out, "%s is back online\n", r.site)
}
