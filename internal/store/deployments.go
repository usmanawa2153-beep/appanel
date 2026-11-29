package store

import (
	"strings"
	"time"
)

// Deployment kinds.
const (
	DeployNode   = "node"
	DeployPython = "python"
	DeployDocker = "docker"
)

// Deployment is an app the panel runs and supervises: a Node.js or Python
// process under systemd, or a Docker container.
type Deployment struct {
	ID      int64  `json:"id"`
	OwnerID int64  `json:"owner_id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	// Node and Python.
	Dir        string `json:"dir,omitempty"`
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	InstallCmd string `json:"install_cmd,omitempty"`
	StartCmd   string `json:"start_cmd,omitempty"`
	// Docker.
	Image         string `json:"image,omitempty"`
	ContainerPort int    `json:"container_port,omitempty"`
	DataPath      string `json:"data_path,omitempty"` // container path kept in a named volume
	// Port is the loopback port the app listens on (PORT for Node/Python,
	// the published port for Docker).
	Port int `json:"port"`
	// Env is never sent to the browser as plain values in lists.
	Env       map[string]string `json:"env,omitempty"`
	SiteID    int64             `json:"site_id,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

// ListDeployments returns a copy of all deployments.
func (s *Store) ListDeployments() []Deployment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Deployment(nil), s.d.Deployments...)
}

// DeploymentByID finds a deployment.
func (s *Store) DeploymentByID(id int64) (Deployment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.d.Deployments {
		if d.ID == id {
			return d, nil
		}
	}
	return Deployment{}, ErrNotFound
}

func (s *Store) deployNameTakenLocked(name string, exceptID int64) bool {
	for _, d := range s.d.Deployments {
		if d.ID != exceptID && strings.EqualFold(d.Name, name) {
			return true
		}
	}
	return false
}

// CreateDeployment adds a deployment with a unique name.
func (s *Store) CreateDeployment(d Deployment) (Deployment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deployNameTakenLocked(d.Name, 0) {
		return Deployment{}, ErrExists
	}
	d.ID = s.d.NextID
	s.d.NextID++
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	s.d.Deployments = append(s.d.Deployments, d)
	if err := s.save(); err != nil {
		s.d.Deployments = s.d.Deployments[:len(s.d.Deployments)-1]
		s.d.NextID--
		return Deployment{}, err
	}
	return d, nil
}

// UpdateDeployment replaces the deployment with the same ID.
func (s *Store) UpdateDeployment(d Deployment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.Deployments {
		if s.d.Deployments[i].ID == d.ID {
			old := s.d.Deployments[i]
			s.d.Deployments[i] = d
			if err := s.save(); err != nil {
				s.d.Deployments[i] = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// DeleteDeployment removes a deployment.
func (s *Store) DeleteDeployment(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.Deployments {
		if s.d.Deployments[i].ID == id {
			old := append([]Deployment(nil), s.d.Deployments...)
			s.d.Deployments = append(s.d.Deployments[:i], s.d.Deployments[i+1:]...)
			if err := s.save(); err != nil {
				s.d.Deployments = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}
