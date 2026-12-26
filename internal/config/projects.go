package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kravtandr/backup-hub/internal/model"
)

// Connection is the only project enrollment material installed on the Hub.
// No project request, workspace manifest or restored SQLite row grants access.
type Connection struct {
	APIVersion  string `json:"apiVersion"`
	Project     string `json:"project"`
	Owner       string `json:"owner"`
	WorkerID    string `json:"workerId"`
	Fingerprint string `json:"fingerprint"`
	AgentID     string `json:"agentId"`
	TokenHash   string `json:"tokenHash"`
}

// InitProject runs beside the offline CA and never overwrites an identity.
func InitProject(caDir, out, endpoint, project, worker, agent, owner string) error {
	if !model.Name(project) || !model.Name(worker) || !model.Name(agent) || !model.Name(owner) ||
		worker == agent || worker == owner || agent == owner || !validURL(endpoint) {
		return errors.New("invalid project enrollment")
	}
	ca, err := loadCA(caDir)
	if err != nil {
		return err
	}
	if err = os.Mkdir(out, 0700); err != nil {
		return err
	}
	if err = writeNew(filepath.Join(out, ".gitignore"), []byte("*\n")); err != nil {
		return err
	}
	reg, err := ca.register(filepath.Join(out, "worker"), project, worker, endpoint)
	if err != nil {
		return err
	}
	dir := filepath.Join(out, "agent")
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	hash, err := issueClient(dir, endpoint, ca)
	if err != nil {
		return err
	}
	return WriteJSON(filepath.Join(out, project+".json"), Connection{
		APIVersion: model.Version, Project: project, Owner: owner, WorkerID: worker, Fingerprint: reg.Fingerprint, AgentID: agent, TokenHash: hash,
	})
}

func (h *Hub) loadConnections() error {
	if h.ProjectsDir == "" {
		return nil
	}
	info, err := os.Lstat(h.ProjectsDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("expected a private projects directory (0700)")
	}
	files, err := os.ReadDir(h.ProjectsDir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(h.ProjectsDir, file.Name())
		if err = privateFile(path, 16384); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var link Connection
		if Decode(bytes.NewReader(data), &link) != nil || link.APIVersion != model.Version || !model.Name(link.Project) || file.Name() != link.Project+".json" {
			return errors.New("invalid project registration")
		}
		owner := -1
		for i, a := range h.Actors {
			if a.Project == link.Project && a.Role == "owner" {
				return errors.New("project already registered")
			}
			if a.ID == link.Owner && a.Role == "owner" {
				owner = i
			}
		}
		if owner < 0 {
			return errors.New("project owner not registered")
		}
		h.Actors[owner].Projects = append(h.Actors[owner].Projects, link.Project)
		h.Actors = append(h.Actors, Actor{ID: link.AgentID, Project: link.Project, Role: "agent", TokenHash: link.TokenHash})
		h.Workers = append(h.Workers, Registration{ID: link.WorkerID, Project: link.Project, Fingerprint: link.Fingerprint})
		h.connections = append(h.connections, link)
	}
	return nil
}

// ExportConnections copies just the validated registrations, preserving the
// original distinction between the Hub's file and per-project grants.
func (h Hub) ExportConnections(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	for _, link := range h.connections {
		if err := WriteJSON(filepath.Join(dir, link.Project+".json"), link); err != nil {
			return err
		}
	}
	return nil
}
