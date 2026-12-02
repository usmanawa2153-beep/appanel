package server

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/usmanawa2153-beep/appanel/internal/auth"
	"github.com/usmanawa2153-beep/appanel/internal/store"
)

var userNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{3,32}$`)

type userView struct {
	ID          int64     `json:"id"`
	Username    string    `json:"username"`
	Role        string    `json:"role"`
	TOTPEnabled bool      `json:"totp_enabled"`
	Created     time.Time `json:"created_at"`
	Self        bool      `json:"self"`
}

func (s *Server) registerUsers(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/users", s.authed(s.handleUserList))
	mux.HandleFunc("POST /api/users", s.authed(s.handleUserCreate))
	mux.HandleFunc("PUT /api/users/{id}", s.authed(s.handleUserUpdate))
	mux.HandleFunc("DELETE /api/users/{id}", s.authed(s.handleUserDelete))
}

func viewOf(u store.User, self int64) userView {
	role := u.Role
	if role == "" {
		role = RoleAdmin
	}
	return userView{u.ID, u.Username, role, u.TOTPEnabled, u.CreatedAt, u.ID == self}
}

func (s *Server) handleUserList(w http.ResponseWriter, r *http.Request) {
	me := userFrom(r)
	out := []userView{}
	for _, u := range s.st.ListUsers() {
		out = append(out, viewOf(u, me.ID))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	switch {
	case !userNameRe.MatchString(in.Username):
		writeErr(w, http.StatusBadRequest, "username must be 3–32 letters, numbers, dots, dashes or underscores")
		return
	case !validRole(in.Role):
		writeErr(w, http.StatusBadRequest, "role must be admin, editor or viewer")
		return
	case len(in.Password) < minPasswordLen:
		writeErr(w, http.StatusBadRequest, "password must be at least 10 characters")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not hash password")
		return
	}
	u, err := s.st.CreateUser(store.User{Username: in.Username, Role: in.Role, PasswordHash: hash})
	if errors.Is(err, store.ErrExists) {
		writeErr(w, http.StatusConflict, "that username is taken")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	logf("user %q (%s) created by %s", u.Username, u.Role, userFrom(r).Username)
	writeJSON(w, http.StatusCreated, viewOf(u, userFrom(r).ID))
}

func (s *Server) adminCount() int {
	n := 0
	for _, u := range s.st.ListUsers() {
		if u.Role == "" || u.Role == RoleAdmin {
			n++
		}
	}
	return n
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	var in struct {
		Role     string `json:"role"`
		Password string `json:"password"`
	}
	if !decode(w, r, maxJSON, &in) {
		return
	}
	u, err := s.st.UserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if in.Role != "" {
		if !validRole(in.Role) {
			writeErr(w, http.StatusBadRequest, "role must be admin, editor or viewer")
			return
		}
		wasAdmin := u.Role == "" || u.Role == RoleAdmin
		if wasAdmin && in.Role != RoleAdmin && s.adminCount() <= 1 {
			writeErr(w, http.StatusConflict, "there must be at least one admin")
			return
		}
		u.Role = in.Role
	}
	if in.Password != "" {
		if len(in.Password) < minPasswordLen {
			writeErr(w, http.StatusBadRequest, "password must be at least 10 characters")
			return
		}
		if u.PasswordHash, err = auth.HashPassword(in.Password); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not hash password")
			return
		}
	}
	if err := s.st.UpdateUser(u); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	if in.Password != "" {
		s.sess.DeleteForUser(u.ID, tokenFrom(r))
	}
	logf("user %q updated by %s", u.Username, userFrom(r).Username)
	writeJSON(w, http.StatusOK, viewOf(u, userFrom(r).ID))
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	me := userFrom(r)
	u, err := s.st.UserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if u.ID == me.ID {
		writeErr(w, http.StatusConflict, "you can't delete your own account")
		return
	}
	if (u.Role == "" || u.Role == RoleAdmin) && s.adminCount() <= 1 {
		writeErr(w, http.StatusConflict, "there must be at least one admin")
		return
	}
	if err := s.st.DeleteUser(id); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save")
		return
	}
	s.sess.DeleteForUser(id, "")
	logf("user %q deleted by %s", u.Username, me.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func parseID(v string) (int64, error) { return strconv.ParseInt(v, 10, 64) }
