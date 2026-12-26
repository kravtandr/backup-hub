// Package client exposes a finite set of calls shared by the CLI and MCP.
// No agent-supplied string is interpreted as a URL, file name or command.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kravtandr/backup-hub/internal/config"
	"github.com/kravtandr/backup-hub/internal/model"
)

type Client struct {
	http  *http.Client
	base  string
	token string
}

func New(cfg config.Client) (*Client, error) {
	token, err := config.Secret(cfg.TokenFile)
	if err != nil {
		return nil, err
	}
	tr, err := (config.TLS{CAFile: cfg.CAFile}).HTTPClient()
	if err != nil {
		return nil, err
	}
	return &Client{http: tr, base: cfg.URL, token: token}, nil
}

type Args struct {
	Project          string
	Manifest         model.ProjectManifest
	ManifestRevision string
	Policy           model.Policy
	Revision         int
	Key              string
	Name             string
	ID               string
	Before           string
	Restore          model.RestoreRequest
}
type request struct {
	method, path    string
	payload         any
	rev             int
	projectRevision string
	key             string
}

func route(action string, a Args) (request, error) {
	read := func(path string) request { return request{method: "GET", path: path} }
	invalid := errors.New("invalid operation arguments")
	switch action {
	case "projects", "status", "capabilities", "policies", "incidents", "audit":
		return read(action), nil
	case "project-preview", "project-apply":
		if !model.Name(a.Manifest.Project) {
			return request{}, invalid
		}
		path := "projects/" + a.Manifest.Project
		if action == "project-preview" {
			return request{method: "POST", path: path + "/preview", payload: a.Manifest}, nil
		}
		if !model.Digest(a.ManifestRevision) {
			return request{}, invalid
		}
		return request{method: "PUT", path: path, payload: a.Manifest, projectRevision: a.ManifestRevision}, nil
	case "runs", "snapshots":
		query := url.Values{}
		if a.Name != "" {
			if !model.Name(a.Name) {
				return request{}, invalid
			}
			query.Set("policy", a.Name)
		}
		if a.Before != "" {
			if !model.RunID(a.Before) {
				return request{}, invalid
			}
			query.Set("before", a.Before)
		}
		if len(query) > 0 {
			return read(action + "?" + query.Encode()), nil
		}
		return read(action), nil
	case "run", "incident":
		if !model.Name(a.ID) {
			return request{}, invalid
		}
		return read(action + "s/" + a.ID), nil
	case "policy-preview":
		return request{method: "POST", path: "policies/preview", payload: a.Policy}, nil
	case "policy-apply":
		if !model.Name(a.Policy.Name) || !model.Name(a.Policy.Project) || a.Revision < 0 {
			return request{}, invalid
		}
		return request{method: "PUT", path: "policies/" + a.Policy.Project + "/" + a.Policy.Name, payload: a.Policy, rev: a.Revision}, nil
	case "backup", "verify":
		if !model.Name(a.Key) || !model.Name(a.Name) {
			return request{}, invalid
		}
		return request{method: "POST", path: "runs", payload: model.RunRequest{Policy: a.Name, Kind: action}, key: a.Key}, nil
	case "restore-preview":
		return request{method: "POST", path: "restores/preview", payload: a.Restore}, nil
	case "restore", "notify-test":
		if !model.Name(a.ID) {
			return request{}, invalid
		}
		path := "restores/" + a.ID + "/execute"
		if action == "notify-test" {
			path = "notification-profiles/" + a.ID + "/test"
		}
		return request{method: "POST", path: path}, nil
	}
	return request{}, errors.New("unknown command")
}

func (c *Client) Do(ctx context.Context, action string, a Args) (json.RawMessage, error) {
	project := a.Project
	if project == "" {
		switch action {
		case "policy-preview", "policy-apply":
			project = a.Policy.Project
		case "project-preview", "project-apply":
			project = a.Manifest.Project
		}
	}
	if project != "" && !model.Name(project) {
		return nil, errors.New("invalid project")
	}
	spec, err := route(action, a)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	if spec.payload != nil {
		if err = json.NewEncoder(&body).Encode(spec.payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, spec.method, c.base+"/v1/"+spec.path, &body)
	if err != nil {
		return nil, errors.New("invalid client configuration")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if project != "" {
		req.Header.Set("X-Backup-Project", project)
	}
	if spec.key != "" {
		req.Header.Set("Idempotency-Key", spec.key)
	}
	if spec.rev > 0 {
		req.Header.Set("If-Match", fmt.Sprintf("\"%d\"", spec.rev))
	}
	if spec.projectRevision != "" {
		req.Header.Set("If-Match", `"`+spec.projectRevision+`"`)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("Hub unavailable or TLS error")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil || !json.Valid(data) {
		return nil, errors.New("invalid response from Hub")
	}
	if res.StatusCode != 200 {
		var problem model.APIError
		if json.Unmarshal(data, &problem) == nil && problem.Code != "" && model.Name(strings.ToLower(problem.Code)) {
			return nil, problem
		}
		return nil, fmt.Errorf("Hub rejected request (%d)", res.StatusCode)
	}
	return data, nil
}
