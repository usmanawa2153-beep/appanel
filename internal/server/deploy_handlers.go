package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/databases"
	"github.com/usmanawa2153-beep/appanel/internal/deploy"
)

// SetDeploy replaces the deploy manager (used by tests).
func (s *Server) SetDeploy(m *deploy.Manager) { s.dep = m }

func depID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeErr(w, http.StatusNotFound, "app not found")
		return 0, false
	}
	return id, true
}

func depErr(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	if errors.Is(err, deploy.ErrNotFound) {
		code = http.StatusNotFound
	}
	writeErr(w, code, err.Error())
}

func (s *Server) registerDeploy(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/deploy", s.authed(s.handleDeployList))
	mux.HandleFunc("POST /api/deploy", s.authed(s.handleDeployCreate))
	mux.HandleFunc("POST /api/deploy-runtimes/{name}", s.authed(s.handleDeployRuntime))
	mux.HandleFunc("GET /api/deploy-presets", s.authed(s.handleDeployPresets))
	mux.HandleFunc("POST /api/deploy-presets/{id}", s.authed(s.handleDeployPreset))
	mux.HandleFunc("GET /api/deploy-jobs/{id}", s.authed(s.handleJob))
	mux.HandleFunc("GET /api/jobs/{id}", s.authed(s.handleJob))
	mux.HandleFunc("GET /api/jobs", s.authed(s.handleJobs))
	mux.HandleFunc("GET /api/deploy/{id}", s.authed(s.handleDeployGet))
	mux.HandleFunc("PUT /api/deploy/{id}", s.authed(s.handleDeployUpdate))
	mux.HandleFunc("DELETE /api/deploy/{id}", s.authed(s.handleDeployDelete))
	mux.HandleFunc("GET /api/deploy/{id}/env", s.authed(s.handleDeployEnv))
	mux.HandleFunc("GET /api/deploy/{id}/logs", s.authed(s.handleDeployLogs))
	mux.HandleFunc("POST /api/deploy/{id}/domain", s.authed(s.handleDeployAttach))
	mux.HandleFunc("DELETE /api/deploy/{id}/domain", s.authed(s.handleDeployDetach))
	mux.HandleFunc("POST /api/deploy/{id}/{action}", s.authed(s.handleDeployAction))
}

func (s *Server) handleDeployList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, map[string]any{
		"apps":     s.dep.List(ctx),
		"runtimes": s.dep.Runtimes(ctx),
	})
}

func (s *Server) busy(w http.ResponseWriter) {
	writeErr(w, http.StatusConflict, "another install is running; wait for it to finish")
}

func (s *Server) handleDeployRuntime(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("async") == "1" {
		name := r.PathValue("name")
		who := userFrom(r).Username
		j, ok := s.startJob("Install "+name, 20*time.Minute, func(ctx context.Context, j *job) (any, string, error) {
			logf("installing runtime %s requested by %s", name, who)
			j.step("Installing " + name)
			log, err := s.dep.InstallRuntime(ctx, name)
			return map[string]any{"runtimes": s.dep.Runtimes(ctx)}, log, err
		})
		if !ok {
			s.busy(w)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"job": j.ID})
		return
	}
	if !s.appBusy.TryLock() {
		writeErr(w, http.StatusConflict, "another install is running; wait for it to finish")
		return
	}
	defer s.appBusy.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	name := r.PathValue("name")
	logf("installing runtime %s requested by %s", name, userFrom(r).Username)
	log, err := s.dep.InstallRuntime(ctx, name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "log": log})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"log": log, "runtimes": s.dep.Runtimes(ctx)})
}

func (s *Server) handleDeployCreate(w http.ResponseWriter, r *http.Request) {
	var in deploy.Input
	if !decode(w, r, maxJSON, &in) {
		return
	}
	in.OwnerID = userFrom(r).ID
	if r.URL.Query().Get("async") == "1" {
		who := userFrom(r).Username
		j, ok := s.startJob("Deploy "+in.Name, 30*time.Minute, func(ctx context.Context, j *job) (any, string, error) {
			logf("deploying app %q (%s) requested by %s", in.Name, in.Kind, who)
			j.step("Installing what the app needs, then downloading and starting it")
			d, log, err := s.dep.Create(ctx, in)
			if err != nil {
				return nil, log, err
			}
			return map[string]any{"app": s.dep.View(ctx, d)}, log, nil
		})
		if !ok {
			s.busy(w)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"job": j.ID})
		return
	}
	if !s.appBusy.TryLock() {
		writeErr(w, http.StatusConflict, "another install is running; wait for it to finish")
		return
	}
	defer s.appBusy.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	logf("deploying app %q (%s) requested by %s", in.Name, in.Kind, userFrom(r).Username)
	d, log, err := s.dep.Create(ctx, in)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, deploy.ErrExists) {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]any{"error": err.Error(), "log": log})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"app": s.dep.View(ctx, d), "log": log})
}

func (s *Server) handleDeployGet(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	d, err := s.st.DeploymentByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "app not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.dep.View(ctx, d))
}

// handleDeployEnv returns the variable values for the editor. It is a separate
// call so the values never appear in lists.
func (s *Server) handleDeployEnv(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	d, err := s.st.DeploymentByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "app not found")
		return
	}
	env := d.Env
	if env == nil {
		env = map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": env})
}

func (s *Server) handleDeployUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	var u deploy.Update
	if !decode(w, r, maxJSON, &u) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	d, err := s.dep.Update(ctx, id, u)
	if err != nil {
		depErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.dep.View(ctx, d))
}

func (s *Server) handleDeployAction(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if action == "redeploy" {
		if !s.appBusy.TryLock() {
			writeErr(w, http.StatusConflict, "another install is running; wait for it to finish")
			return
		}
		defer s.appBusy.Unlock()
	} else {
		var c context.CancelFunc
		ctx, c = context.WithTimeout(r.Context(), time.Minute)
		defer c()
	}
	log, err := s.dep.Action(ctx, id, action)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, deploy.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSON(w, code, map[string]any{"error": err.Error(), "log": log})
		return
	}
	d, _ := s.st.DeploymentByID(id)
	writeJSON(w, http.StatusOK, map[string]any{"app": s.dep.View(ctx, d), "log": log})
}

func (s *Server) handleDeployLogs(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := s.dep.Logs(ctx, id, lines)
	if err != nil {
		depErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": out})
}

func (s *Server) handleDeployAttach(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	var in struct {
		Domain string `json:"domain"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, err := s.dep.Attach(ctx, id, in.Domain); err != nil {
		depErr(w, err)
		return
	}
	d, _ := s.st.DeploymentByID(id)
	writeJSON(w, http.StatusOK, s.dep.View(ctx, d))
}

func (s *Server) handleDeployDetach(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.dep.Detach(ctx, id); err != nil {
		depErr(w, err)
		return
	}
	d, _ := s.st.DeploymentByID(id)
	writeJSON(w, http.StatusOK, s.dep.View(ctx, d))
}

func (s *Server) handleDeployDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := depID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := s.dep.Delete(ctx, id, r.URL.Query().Get("files") == "1"); err != nil {
		depErr(w, err)
		return
	}
	logf("app %d removed by %s", id, userFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeployPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"presets": deploy.Presets()})
}

type presetReq struct {
	Name   string            `json:"name"`
	Domain string            `json:"domain"`
	Values map[string]string `json:"values"`
}

// handleDeployPreset sets up a ready-made app end to end in the background:
// runtimes, database, secrets, build, service and (optionally) the domain.
func (s *Server) handleDeployPreset(w http.ResponseWriter, r *http.Request) {
	p, ok := deploy.PresetByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown app")
		return
	}
	var req presetReq
	if !decode(w, r, maxJSON, &req) {
		return
	}
	req.Name = strings.ToLower(strings.TrimSpace(req.Name))
	if req.Name == "" {
		req.Name = p.ID
	}
	req.Domain = strings.ToLower(strings.TrimSpace(req.Domain))
	owner, who := userFrom(r).ID, userFrom(r).Username
	for _, d := range s.st.ListDeployments() {
		if d.Name == req.Name {
			writeErr(w, http.StatusConflict, "an app named "+req.Name+" already exists")
			return
		}
	}
	j, ok := s.startJob("Deploy "+p.Label, 45*time.Minute, func(ctx context.Context, j *job) (any, string, error) {
		logf("one-click deploy %s as %q requested by %s", p.ID, req.Name, who)
		var log strings.Builder
		var pdb deploy.PresetDB
		if p.NeedsMySQL {
			j.step("Setting up MySQL")
			if !s.db.Status(ctx, databases.MySQL).Installed {
				out, err := s.db.Install(ctx, databases.MySQL)
				log.WriteString(out + "\n")
				if err != nil {
					return nil, log.String(), errors.New("could not install MySQL: " + err.Error())
				}
			}
			j.step("Creating the database")
			dbName := strings.ReplaceAll(req.Name, "-", "_")
			c, err := s.db.Create(ctx, databases.MySQL, dbName)
			if errors.Is(err, databases.ErrExists) {
				c, err = s.db.ResetPassword(ctx, databases.MySQL, dbName)
			}
			if err != nil {
				return nil, log.String(), errors.New("could not create the database: " + err.Error())
			}
			pdb = deploy.PresetDB{Name: c.Name, User: c.User, Password: c.Password, Host: "127.0.0.1", Port: c.Port}
			if pdb.Port == 0 {
				pdb.Port = 3306
			}
		}
		url := ""
		if req.Domain != "" {
			url = "https://" + req.Domain
		}
		in, err := s.dep.BuildInput(p, req.Name, url, req.Values, pdb)
		if err != nil {
			return nil, log.String(), err
		}
		in.OwnerID = owner
		j.step("Installing Node.js if needed, downloading the code and building it (this takes a few minutes)")
		d, out, err := s.dep.Create(ctx, in)
		log.WriteString(out)
		if err != nil {
			return nil, log.String(), err
		}
		res := map[string]any{"after": p.AfterSetup, "id": d.ID}
		if req.Domain != "" {
			j.step("Adding the domain")
			if _, err := s.dep.Attach(ctx, d.ID, req.Domain); err != nil {
				res["warning"] = "The app is running but the domain could not be added: " + err.Error()
			}
		} else {
			res["warning"] = "No domain yet. Add one on the app page, then set APP_URL under Environment to the same address."
		}
		res["app"] = s.dep.View(ctx, d)
		return res, log.String(), nil
	})
	if !ok {
		s.busy(w)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": j.ID})
}
