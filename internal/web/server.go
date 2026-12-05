// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 The MetaBoard authors

package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gotunix.net/metaboard/internal/git"
	"gotunix.net/metaboard/internal/models"
	"gotunix.net/metaboard/internal/store"
	"gotunix.net/metaboard/internal/version"
)

//go:embed static/*
var staticFS embed.FS

const (
	DefaultHost = "127.0.0.1"
	DefaultPort = 8080
	maxBodySize = 1 << 20 // 1 MiB
)

// Config configures the local MetaBoard web server.
type Config struct {
	Store       *store.Store
	Host        string
	Port        int
	AllowRemote bool
	AutoCommit  bool
}

// ValidateBindHost enforces loopback-only binding unless allowRemote is true.
func ValidateBindHost(host string, allowRemote bool) error {
	h := strings.TrimSpace(host)
	if h == "" {
		return fmt.Errorf("bind host must not be empty")
	}
	if allowRemote {
		return nil
	}
	if strings.EqualFold(h, "localhost") {
		return nil
	}
	ip := net.ParseIP(h)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to bind to non-loopback host %q without --allow-remote (default is %s)", host, DefaultHost)
}

// Server serves the embedded local web interface and JSON API backed by store.Store.
type Server struct {
	store      *store.Store
	autoCommit bool
	mu         sync.Mutex
	handler    http.Handler
}

// NewServer constructs a configured web Server.
func NewServer(cfg Config) (*Server, error) {
	st := cfg.Store
	if st == nil {
		st = store.NewStore("")
	}

	s := &Server{
		store:      st,
		autoCommit: cfg.AutoCommit,
	}

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	cop := http.NewCrossOriginProtection()
	s.handler = securityHeadersMiddleware(cop.Handler(mux))
	return s, nil
}

// Handler returns the root http.Handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.handler
}

// ListenAndServe validates the bind host, listens, and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, host string, port int, allowRemote bool) error {
	if err := ValidateBindHost(host, allowRemote); err != nil {
		return err
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}
	return s.Serve(ctx, ln)
}

// Serve serves HTTP requests on ln until ctx is cancelled, then gracefully shuts down.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	// Board snapshot & metadata
	mux.HandleFunc("GET /api/board", s.handleGetBoard)

	// Milestones
	mux.HandleFunc("GET /api/milestones", s.handleListMilestones)
	mux.HandleFunc("POST /api/milestones", s.handleCreateMilestone)
	mux.HandleFunc("GET /api/milestones/{id}", s.handleGetMilestone)
	mux.HandleFunc("PUT /api/milestones/{id}", s.handleUpdateMilestone)
	mux.HandleFunc("PATCH /api/milestones/{id}/status", s.handleUpdateMilestoneStatus)
	mux.HandleFunc("DELETE /api/milestones/{id}", s.handleDeleteMilestone)

	// Tasks
	mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("PUT /api/tasks/{id}", s.handleUpdateTask)
	mux.HandleFunc("PATCH /api/tasks/{id}/status", s.handleUpdateTaskStatus)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	mux.HandleFunc("GET /api/tasks/{id}/plan", s.handleGetTaskPlan)
	mux.HandleFunc("POST /api/tasks/{id}/plan/init", s.handleInitTaskPlan)
	mux.HandleFunc("PUT /api/tasks/{id}/plan", s.handleSaveTaskPlan)

	// Pull Requests
	mux.HandleFunc("GET /api/pullrequests", s.handleListPullRequests)
	mux.HandleFunc("POST /api/pullrequests", s.handleCreatePullRequest)
	mux.HandleFunc("GET /api/pullrequests/{id}", s.handleGetPullRequest)
	mux.HandleFunc("PUT /api/pullrequests/{id}", s.handleUpdatePullRequest)
	mux.HandleFunc("PATCH /api/pullrequests/{id}/status", s.handleUpdatePullRequestStatus)
	mux.HandleFunc("DELETE /api/pullrequests/{id}", s.handleDeletePullRequest)
	mux.HandleFunc("GET /api/pullrequests/{id}/markdown", s.handleGetPullRequestMarkdown)
	mux.HandleFunc("PUT /api/pullrequests/{id}/markdown", s.handleSavePullRequestMarkdown)

	// Links
	mux.HandleFunc("POST /api/links", s.handleLinkEntities)
	mux.HandleFunc("DELETE /api/links/{child}", s.handleUnlinkEntity)

	// Embedded static frontend
	subFS, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(fmt.Sprintf("embedded static fs error: %v", err))
	}
	fileServer := http.FileServer(http.FS(subFS))
	mux.Handle("GET /", fileServer)
}

func (s *Server) withWriteLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.store.AcquireLock()
	if err != nil {
		return err
	}
	defer unlock()

	return fn()
}

func (s *Server) maybeAutoCommit(paths []string, msg string) {
	if !s.autoCommit || len(paths) == 0 {
		return
	}
	root, err := s.store.GetDataRoot()
	if err != nil || !git.IsGitRepo(root) {
		return
	}
	unique := make([]string, 0, len(paths))
	seen := make(map[string]bool)
	for _, p := range paths {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if !seen[abs] {
			seen[abs] = true
			unique = append(unique, abs)
		}
	}
	if len(unique) > 0 {
		_ = git.Commit(root, unique, msg)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func normalizeStatus(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "_", "-"))
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "not found")
}

// --- API Response Types ---

type boardResponse struct {
	AppName       string                `json:"app_name"`
	AppVersion    string                `json:"app_version"`
	DataRoot      string                `json:"data_root"`
	Milestones    []models.Milestone    `json:"milestones"`
	Tasks         []models.Task         `json:"tasks"`
	PullRequests  []models.PullRequest  `json:"pull_requests"`
	ValidStatuses validStatusesResponse `json:"valid_statuses"`
}

type validStatusesResponse struct {
	Milestone   []string `json:"milestone"`
	Task        []string `json:"task"`
	PullRequest []string `json:"pull_request"`
}

func (s *Server) handleGetBoard(w http.ResponseWriter, r *http.Request) {
	root, err := s.store.GetDataRoot()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	milestones, err := s.store.ListMilestones()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tasks, err := s.store.ListTasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	prs, err := s.store.ListPullRequests()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if milestones == nil {
		milestones = []models.Milestone{}
	}
	if tasks == nil {
		tasks = []models.Task{}
	}
	if prs == nil {
		prs = []models.PullRequest{}
	}

	writeJSON(w, http.StatusOK, boardResponse{
		AppName:      version.AppName,
		AppVersion:   version.AppVersion,
		DataRoot:     root,
		Milestones:   milestones,
		Tasks:        tasks,
		PullRequests: prs,
		ValidStatuses: validStatusesResponse{
			Milestone:   models.ValidMilestoneStatuses,
			Task:        models.ValidTaskStatuses,
			PullRequest: models.ValidPullRequestStatuses,
		},
	})
}

// --- Milestones ---

func (s *Server) handleListMilestones(w http.ResponseWriter, r *http.Request) {
	ms, err := s.store.ListMilestones()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ms == nil {
		ms = []models.Milestone{}
	}
	writeJSON(w, http.StatusOK, ms)
}

type createMilestoneRequest struct {
	Title       string `json:"title"`
	Slug        string `json:"slug"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

func (s *Server) handleCreateMilestone(w http.ResponseWriter, r *http.Request) {
	var req createMilestoneRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Slug = strings.TrimSpace(req.Slug)
	if req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if req.Status != "" {
		req.Status = normalizeStatus(req.Status)
		if !models.IsValidStatus(req.Status, models.ValidMilestoneStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid milestone status %q", req.Status))
			return
		}
	}

	var created *models.Milestone
	err := s.withWriteLock(func() error {
		slug, err := s.store.CreateMilestone(req.Title, req.Slug, req.Description)
		if err != nil {
			return err
		}
		if req.Status != "" && req.Status != models.StatusBacklog {
			if err := s.store.UpdateMilestoneStatus(slug, req.Status); err != nil {
				return err
			}
		}
		m, err := s.store.GetMilestone(slug)
		if err != nil {
			return err
		}
		created = m
		if path, err := s.store.GetMilestonePath(m.ID); err == nil {
			s.maybeAutoCommit([]string{path}, fmt.Sprintf("boards: create milestone [%s] - %s", m.Slug, m.Title))
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

type milestoneDetailResponse struct {
	Milestone models.Milestone   `json:"milestone"`
	History   []models.Milestone `json:"history"`
}

func (s *Server) handleGetMilestone(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, err := s.store.GetMilestone(id)
	if err != nil {
		status := http.StatusInternalServerError
		if isNotFoundErr(err) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	history, err := s.store.GetMilestoneHistory(m.ID)
	if err != nil {
		history = []models.Milestone{*m}
	}
	writeJSON(w, http.StatusOK, milestoneDetailResponse{
		Milestone: *m,
		History:   history,
	})
}

type updateMilestoneRequest struct {
	Title       *string   `json:"title"`
	Slug        *string   `json:"slug"`
	Status      *string   `json:"status"`
	Description *string   `json:"description"`
	Tasks       *[]string `json:"tasks"`
}

func (s *Server) handleUpdateMilestone(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateMilestoneRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	if req.Status != nil {
		st := normalizeStatus(*req.Status)
		if !models.IsValidStatus(st, models.ValidMilestoneStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid milestone status %q", *req.Status))
			return
		}
		req.Status = &st
	}

	var updated *models.Milestone
	var notFound bool
	err := s.withWriteLock(func() error {
		m, err := s.store.GetMilestone(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		if req.Title != nil {
			title := strings.TrimSpace(*req.Title)
			if title == "" {
				return fmt.Errorf("title cannot be empty")
			}
			m.Title = title
		}
		if req.Slug != nil {
			slug := strings.TrimSpace(*req.Slug)
			if slug == "" {
				return fmt.Errorf("slug cannot be empty")
			}
			m.Slug = slug
		}
		if req.Status != nil {
			m.Status = *req.Status
			if m.Status == models.StatusCompleted {
				if m.CompletedAt == "" {
					m.CompletedAt = time.Now().Format(time.RFC3339Nano)
				}
			} else {
				m.CompletedAt = ""
			}
		}
		if req.Description != nil {
			m.Description = *req.Description
		}
		if req.Tasks != nil {
			m.Tasks = *req.Tasks
		}
		if err := s.store.SaveMilestone(*m); err != nil {
			return err
		}
		reloaded, err := s.store.GetMilestone(m.ID)
		if err != nil {
			return err
		}
		updated = reloaded
		if path, err := s.store.GetMilestonePath(m.ID); err == nil {
			s.maybeAutoCommit([]string{path}, fmt.Sprintf("boards: update milestone [%s] - %s", reloaded.Slug, reloaded.Title))
		}
		return nil
	})
	if err != nil {
		if notFound {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if strings.Contains(err.Error(), "cannot be empty") {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

type statusUpdateRequest struct {
	Status string `json:"status"`
}

func (s *Server) handleUpdateMilestoneStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req statusUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	status := normalizeStatus(req.Status)
	if !models.IsValidStatus(status, models.ValidMilestoneStatuses) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid milestone status %q", req.Status))
		return
	}

	var updated *models.Milestone
	var notFound bool
	err := s.withWriteLock(func() error {
		if err := s.store.UpdateMilestoneStatus(id, status); err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		m, err := s.store.GetMilestone(id)
		if err != nil {
			return err
		}
		updated = m
		if path, err := s.store.GetMilestonePath(m.ID); err == nil {
			s.maybeAutoCommit([]string{path}, fmt.Sprintf("boards: milestone [%s] status -> %s", m.Slug, m.Status))
		}
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteMilestone(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var notFound bool
	var conflict bool
	err := s.withWriteLock(func() error {
		m, err := s.store.GetMilestone(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		path, _ := s.store.GetMilestonePath(m.ID)
		if err := s.store.DeleteMilestone(m.ID); err != nil {
			if strings.Contains(err.Error(), "linked tasks") {
				conflict = true
			}
			return err
		}
		s.maybeAutoCommit([]string{path}, fmt.Sprintf("boards: delete milestone [%s]", m.Slug))
		return nil
	})
	if err != nil {
		switch {
		case notFound:
			writeError(w, http.StatusNotFound, err.Error())
		case conflict:
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Tasks ---

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	ts, err := s.store.ListTasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ts == nil {
		ts = []models.Task{}
	}
	writeJSON(w, http.StatusOK, ts)
}

type createTaskRequest struct {
	Title       string   `json:"title"`
	Slug        string   `json:"slug"`
	Status      string   `json:"status"`
	Priority    string   `json:"priority"`
	Type        string   `json:"type"`
	AssignedTo  string   `json:"assigned_to"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	DependsOn   []string `json:"depends_on"`
	Milestone   string   `json:"milestone"`
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Slug = strings.TrimSpace(req.Slug)
	if req.Title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if req.Priority == "" {
		req.Priority = "NORMAL"
	}
	if req.Type == "" {
		req.Type = "FEATURE"
	}
	if req.Status != "" {
		req.Status = normalizeStatus(req.Status)
		if !models.IsValidStatus(req.Status, models.ValidTaskStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid task status %q", req.Status))
			return
		}
	}

	var created *models.Task
	var badReq bool
	err := s.withWriteLock(func() error {
		ms := strings.TrimSpace(req.Milestone)
		if ms != "" {
			if _, err := s.store.GetMilestone(ms); err != nil {
				badReq = true
				return fmt.Errorf("milestone %q not found", ms)
			}
		}

		slug, err := s.store.CreateTask(req.Title, req.Slug, req.Priority, req.Type, strings.TrimSpace(req.AssignedTo), req.Description)
		if err != nil {
			return err
		}

		needsUpdate := false
		upd := store.TaskUpdate{}
		if req.Status != "" && req.Status != models.StatusBacklog {
			st := req.Status
			upd.Status = &st
			needsUpdate = true
		}
		if len(req.Tags) > 0 {
			tags := cleanStringSlice(req.Tags)
			upd.Tags = &tags
			needsUpdate = true
		}
		if len(req.DependsOn) > 0 {
			deps := cleanStringSlice(req.DependsOn)
			upd.DependsOn = &deps
			needsUpdate = true
		}
		if needsUpdate {
			if err := s.store.UpdateTask(slug, upd); err != nil {
				return err
			}
		}

		t, err := s.store.GetTask(slug)
		if err != nil {
			return err
		}

		var commitPaths []string
		if p, err := s.store.GetTaskPath(t.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		if ms != "" {
			if err := s.store.LinkEntities(t.ID, ms); err != nil {
				return err
			}
			if m, err := s.store.GetMilestone(ms); err == nil {
				if mp, err := s.store.GetMilestonePath(m.ID); err == nil {
					commitPaths = append(commitPaths, mp)
				}
			}
		}

		created = t
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: create task [%s] - %s", t.Slug, t.Title))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if badReq {
			code = http.StatusBadRequest
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

type taskDetailResponse struct {
	Task          models.Task   `json:"task"`
	MilestoneID   string        `json:"milestone_id"`
	MilestoneSlug string        `json:"milestone_slug"`
	History       []models.Task `json:"history"`
	PlanExists    bool          `json:"plan_exists"`
	PlanPath      string        `json:"plan_path"`
	PlanContent   string        `json:"plan_content"`
}

func (s *Server) findTaskMilestone(taskID string) (string, string) {
	ms, err := s.store.ListMilestones()
	if err != nil {
		return "", ""
	}
	for _, m := range ms {
		for _, tID := range m.Tasks {
			if tID == taskID {
				return m.ID, m.Slug
			}
		}
	}
	return "", ""
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.store.GetTask(id)
	if err != nil {
		code := http.StatusInternalServerError
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	history, err := s.store.GetTaskHistory(t.ID)
	if err != nil {
		history = []models.Task{*t}
	}
	mID, mSlug := s.findTaskMilestone(t.ID)
	planPath, _ := s.store.GetTaskPlanPath(t.ID)
	planExists := false
	planContent := ""
	if planPath != "" {
		if b, err := os.ReadFile(planPath); err == nil {
			planExists = true
			planContent = string(b)
		}
	}

	writeJSON(w, http.StatusOK, taskDetailResponse{
		Task:          *t,
		MilestoneID:   mID,
		MilestoneSlug: mSlug,
		History:       history,
		PlanExists:    planExists,
		PlanPath:      planPath,
		PlanContent:   planContent,
	})
}

type updateTaskRequest struct {
	Title       *string   `json:"title"`
	Slug        *string   `json:"slug"`
	Status      *string   `json:"status"`
	Priority    *string   `json:"priority"`
	Type        *string   `json:"type"`
	AssignedTo  *string   `json:"assigned_to"`
	Description *string   `json:"description"`
	Tags        *[]string `json:"tags"`
	DependsOn   *[]string `json:"depends_on"`
	Milestone   *string   `json:"milestone"`
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateTaskRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	if req.Status != nil {
		st := normalizeStatus(*req.Status)
		if !models.IsValidStatus(st, models.ValidTaskStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid task status %q", *req.Status))
			return
		}
		req.Status = &st
	}

	var updated *models.Task
	var notFound bool
	var badReq bool
	err := s.withWriteLock(func() error {
		t, err := s.store.GetTask(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}

		oldMID, _ := s.findTaskMilestone(t.ID)
		var commitPaths []string
		if tp, err := s.store.GetTaskPath(t.ID); err == nil {
			commitPaths = append(commitPaths, tp)
		}

		if req.Title != nil {
			title := strings.TrimSpace(*req.Title)
			if title == "" {
				badReq = true
				return fmt.Errorf("title cannot be empty")
			}
			req.Title = &title
		}

		if req.Slug != nil {
			slug := strings.TrimSpace(*req.Slug)
			if slug == "" {
				badReq = true
				return fmt.Errorf("slug cannot be empty")
			}
			req.Slug = &slug
		}

		// Use SaveTask directly if slug changed, otherwise use store.UpdateTask.
		slugChanged := req.Slug != nil && *req.Slug != t.Slug
		if slugChanged {
			if req.Title != nil {
				t.Title = *req.Title
			}
			t.Slug = strings.TrimSpace(*req.Slug)
			if req.Status != nil {
				t.Status = *req.Status
			}
			if req.Priority != nil {
				t.Priority = strings.ToUpper(strings.TrimSpace(*req.Priority))
			}
			if req.Type != nil {
				t.Type = strings.ToUpper(strings.TrimSpace(*req.Type))
			}
			if req.AssignedTo != nil {
				t.AssignedTo = strings.TrimSpace(*req.AssignedTo)
			}
			if req.Description != nil {
				t.Description = *req.Description
			}
			if req.Tags != nil {
				t.Tags = cleanStringSlice(*req.Tags)
			}
			if req.DependsOn != nil {
				t.DependsOn = cleanStringSlice(*req.DependsOn)
			}
			if t.Status == models.StatusCompleted {
				if t.CompletedAt == "" {
					t.CompletedAt = time.Now().Format(time.RFC3339Nano)
				}
			} else {
				t.CompletedAt = ""
			}
			if err := s.store.SaveTask(*t); err != nil {
				return err
			}
		} else {
			upd := store.TaskUpdate{
				Title:       req.Title,
				Status:      req.Status,
				Priority:    req.Priority,
				Type:        req.Type,
				AssignedTo:  req.AssignedTo,
				Description: req.Description,
			}
			if req.Tags != nil {
				cleaned := cleanStringSlice(*req.Tags)
				upd.Tags = &cleaned
			}
			if req.DependsOn != nil {
				cleaned := cleanStringSlice(*req.DependsOn)
				upd.DependsOn = &cleaned
			}
			if err := s.store.UpdateTask(t.ID, upd); err != nil {
				return err
			}
		}

		if req.Milestone != nil {
			targetMilestone := strings.TrimSpace(*req.Milestone)
			if targetMilestone == "" {
				if oldMID != "" {
					if err := s.store.UnlinkEntity(t.ID); err != nil {
						return err
					}
					if mp, err := s.store.GetMilestonePath(oldMID); err == nil {
						commitPaths = append(commitPaths, mp)
					}
				}
			} else {
				newM, err := s.store.GetMilestone(targetMilestone)
				if err != nil {
					badReq = true
					return err
				}
				if newM.ID != oldMID {
					if err := s.store.LinkEntities(t.ID, newM.ID); err != nil {
						return err
					}
					if oldMID != "" {
						if mp, err := s.store.GetMilestonePath(oldMID); err == nil {
							commitPaths = append(commitPaths, mp)
						}
					}
					if mp, err := s.store.GetMilestonePath(newM.ID); err == nil {
						commitPaths = append(commitPaths, mp)
					}
				}
			}
		}

		reloaded, err := s.store.GetTask(t.ID)
		if err != nil {
			return err
		}
		updated = reloaded
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: update task [%s] - %s", reloaded.Slug, reloaded.Title))
		return nil
	})
	if err != nil {
		switch {
		case notFound:
			writeError(w, http.StatusNotFound, err.Error())
		case badReq:
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUpdateTaskStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req statusUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	status := normalizeStatus(req.Status)
	if !models.IsValidStatus(status, models.ValidTaskStatuses) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid task status %q", req.Status))
		return
	}

	var updated *models.Task
	var notFound bool
	err := s.withWriteLock(func() error {
		if err := s.store.UpdateTaskStatus(id, status); err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		t, err := s.store.GetTask(id)
		if err != nil {
			return err
		}
		updated = t
		if path, err := s.store.GetTaskPath(t.ID); err == nil {
			s.maybeAutoCommit([]string{path}, fmt.Sprintf("boards: task [%s] status -> %s", t.Slug, t.Status))
		}
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var notFound bool
	err := s.withWriteLock(func() error {
		t, err := s.store.GetTask(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}

		var commitPaths []string
		if p, err := s.store.GetTaskPath(t.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		if mp, err := s.store.GetTaskPlanPath(t.ID); err == nil {
			if _, statErr := os.Stat(mp); statErr == nil {
				commitPaths = append(commitPaths, mp)
			}
		}
		if mID, _ := s.findTaskMilestone(t.ID); mID != "" {
			if p, err := s.store.GetMilestonePath(mID); err == nil {
				commitPaths = append(commitPaths, p)
			}
		}

		if err := s.store.DeleteTask(t.ID); err != nil {
			return err
		}
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: delete task [%s]", t.Slug))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type markdownSidecarResponse struct {
	Exists  bool   `json:"exists"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (s *Server) handleGetTaskPlan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.store.GetTask(id)
	if err != nil {
		code := http.StatusInternalServerError
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	planPath, err := s.store.GetTaskPlanPath(t.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	b, err := os.ReadFile(planPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, markdownSidecarResponse{Exists: false, Path: planPath, Content: ""})
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, markdownSidecarResponse{Exists: true, Path: planPath, Content: string(b)})
}

func (s *Server) handleInitTaskPlan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var resp markdownSidecarResponse
	var notFound bool
	err := s.withWriteLock(func() error {
		t, err := s.store.GetTask(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		planPath, err := s.store.EnsureTaskPlan(t.Slug)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(planPath)
		if err != nil {
			return err
		}
		resp = markdownSidecarResponse{Exists: true, Path: planPath, Content: string(b)}
		s.maybeAutoCommit([]string{planPath}, fmt.Sprintf("boards: plan created for task %s", t.Slug))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type saveMarkdownRequest struct {
	Content string `json:"content"`
}

func (s *Server) handleSaveTaskPlan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req saveMarkdownRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	var resp markdownSidecarResponse
	var notFound bool
	err := s.withWriteLock(func() error {
		t, err := s.store.GetTask(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		planPath, err := s.store.GetTaskPlanPath(t.ID)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(planPath), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(planPath, []byte(req.Content), 0644); err != nil {
			return err
		}
		resp = markdownSidecarResponse{Exists: true, Path: planPath, Content: req.Content}
		s.maybeAutoCommit([]string{planPath}, fmt.Sprintf("boards: update plan for task [%s]", t.Slug))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Pull Requests ---

func (s *Server) handleListPullRequests(w http.ResponseWriter, r *http.Request) {
	prs, err := s.store.ListPullRequests()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if prs == nil {
		prs = []models.PullRequest{}
	}
	writeJSON(w, http.StatusOK, prs)
}

type createPullRequestRequest struct {
	Slug        string   `json:"slug"`
	BaseBranch  string   `json:"base_branch"`
	HeadBranch  string   `json:"head_branch"`
	SourceRepo  string   `json:"source_repo"`
	DestRepo    string   `json:"dest_repo"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Tasks       []string `json:"tasks"`
}

func (s *Server) handleCreatePullRequest(w http.ResponseWriter, r *http.Request) {
	var req createPullRequestRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	req.BaseBranch = strings.TrimSpace(req.BaseBranch)
	req.HeadBranch = strings.TrimSpace(req.HeadBranch)
	if req.BaseBranch == "" {
		req.BaseBranch = "main"
	}
	if req.HeadBranch == "" {
		writeError(w, http.StatusBadRequest, "head_branch is required")
		return
	}
	if req.Status != "" {
		req.Status = normalizeStatus(req.Status)
		if !models.IsValidStatus(req.Status, models.ValidPullRequestStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid pull request status %q", req.Status))
			return
		}
	}

	var created *models.PullRequest
	var badReq bool
	err := s.withWriteLock(func() error {
		taskRefs := cleanStringSlice(req.Tasks)
		resolvedTaskIDs := make([]string, 0, len(taskRefs))
		for _, taskRef := range taskRefs {
			t, err := s.store.GetTask(taskRef)
			if err != nil {
				badReq = true
				return fmt.Errorf("task %q not found", taskRef)
			}
			resolvedTaskIDs = append(resolvedTaskIDs, t.ID)
		}

		slug, err := s.store.CreatePullRequest(
			strings.TrimSpace(req.Slug),
			req.BaseBranch,
			req.HeadBranch,
			strings.TrimSpace(req.SourceRepo),
			strings.TrimSpace(req.DestRepo),
			req.Description,
		)
		if err != nil {
			return err
		}
		if req.Status != "" && req.Status != models.StatusDraft {
			if err := s.store.UpdatePullRequestStatus(slug, req.Status); err != nil {
				return err
			}
		}

		pr, err := s.store.GetPullRequest(slug)
		if err != nil {
			return err
		}
		var commitPaths []string
		if p, err := s.store.GetPullRequestPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		if mdp, err := s.store.GetPullRequestMarkdownPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, mdp)
		}

		for _, taskID := range resolvedTaskIDs {
			if err := s.store.LinkEntities(pr.ID, taskID); err != nil {
				return err
			}
			if tp, err := s.store.GetTaskPath(taskID); err == nil {
				commitPaths = append(commitPaths, tp)
			}
		}

		reloaded, err := s.store.GetPullRequest(pr.ID)
		if err != nil {
			return err
		}
		created = reloaded
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: create pullrequest [%s] - %s -> %s", reloaded.Slug, reloaded.HeadBranch, reloaded.BaseBranch))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if badReq {
			code = http.StatusBadRequest
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

type pullRequestDetailResponse struct {
	PullRequest     models.PullRequest   `json:"pull_request"`
	History         []models.PullRequest `json:"history"`
	MarkdownExists  bool                 `json:"markdown_exists"`
	MarkdownPath    string               `json:"markdown_path"`
	MarkdownContent string               `json:"markdown_content"`
}

func (s *Server) handleGetPullRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	pr, err := s.store.GetPullRequest(id)
	if err != nil {
		code := http.StatusInternalServerError
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	history, err := s.store.GetPullRequestHistory(pr.ID)
	if err != nil {
		history = []models.PullRequest{*pr}
	}
	mdPath, _ := s.store.GetPullRequestMarkdownPath(pr.ID)
	mdExists := false
	mdContent := ""
	if mdPath != "" {
		if b, err := os.ReadFile(mdPath); err == nil {
			mdExists = true
			mdContent = string(b)
		}
	}
	writeJSON(w, http.StatusOK, pullRequestDetailResponse{
		PullRequest:     *pr,
		History:         history,
		MarkdownExists:  mdExists,
		MarkdownPath:    mdPath,
		MarkdownContent: mdContent,
	})
}

type updatePullRequestRequest struct {
	Slug        *string   `json:"slug"`
	Status      *string   `json:"status"`
	BaseBranch  *string   `json:"base_branch"`
	HeadBranch  *string   `json:"head_branch"`
	SourceRepo  *string   `json:"source_repo"`
	DestRepo    *string   `json:"dest_repo"`
	Description *string   `json:"description"`
	Tasks       *[]string `json:"tasks"`
}

func (s *Server) handleUpdatePullRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updatePullRequestRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	if req.Status != nil {
		st := normalizeStatus(*req.Status)
		if !models.IsValidStatus(st, models.ValidPullRequestStatuses) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid pull request status %q", *req.Status))
			return
		}
		req.Status = &st
	}

	var updated *models.PullRequest
	var notFound bool
	var badReq bool
	err := s.withWriteLock(func() error {
		pr, err := s.store.GetPullRequest(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}

		var commitPaths []string
		if p, err := s.store.GetPullRequestPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		if mdp, err := s.store.GetPullRequestMarkdownPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, mdp)
		}

		if req.Slug != nil {
			slug := strings.TrimSpace(*req.Slug)
			if slug == "" {
				badReq = true
				return fmt.Errorf("slug cannot be empty")
			}
			req.Slug = &slug
		}
		if req.HeadBranch != nil {
			hb := strings.TrimSpace(*req.HeadBranch)
			if hb == "" {
				badReq = true
				return fmt.Errorf("head_branch cannot be empty")
			}
			req.HeadBranch = &hb
		}
		if req.BaseBranch != nil {
			bb := strings.TrimSpace(*req.BaseBranch)
			if bb == "" {
				badReq = true
				return fmt.Errorf("base_branch cannot be empty")
			}
			req.BaseBranch = &bb
		}

		// Pre-validate task refs before mutating anything on disk.
		var resolvedIDs []string
		var newSet map[string]bool
		if req.Tasks != nil {
			resolvedIDs = make([]string, 0, len(*req.Tasks))
			newSet = make(map[string]bool)
			for _, ref := range cleanStringSlice(*req.Tasks) {
				t, err := s.store.GetTask(ref)
				if err != nil {
					badReq = true
					return err
				}
				if !newSet[t.ID] {
					newSet[t.ID] = true
					resolvedIDs = append(resolvedIDs, t.ID)
				}
			}
		}

		// Handle slug change if requested.
		if req.Slug != nil && *req.Slug != pr.Slug {
			pr.Slug = *req.Slug
			if err := s.store.SavePullRequest(*pr); err != nil {
				return err
			}
		}

		// Only force-overwrite the Markdown ## Description section when description text actually changed.
		var descPtr *string
		if req.Description != nil && *req.Description != pr.Description {
			descPtr = req.Description
		}
		upd := store.PullRequestUpdate{
			Status:      req.Status,
			BaseBranch:  req.BaseBranch,
			HeadBranch:  req.HeadBranch,
			Description: descPtr,
			SourceRepo:  req.SourceRepo,
			DestRepo:    req.DestRepo,
		}
		if upd.Status != nil || upd.BaseBranch != nil || upd.HeadBranch != nil || upd.Description != nil || upd.SourceRepo != nil || upd.DestRepo != nil {
			if err := s.store.UpdatePullRequest(pr.ID, upd); err != nil {
				return err
			}
		}

		if req.Tasks != nil {
			latest, err := s.store.GetPullRequest(pr.ID)
			if err != nil {
				return err
			}
			oldSet := make(map[string]bool)
			for _, oldID := range latest.Tasks {
				oldSet[oldID] = true
			}

			tasksChanged := len(oldSet) != len(newSet)
			if !tasksChanged {
				for id := range newSet {
					if !oldSet[id] {
						tasksChanged = true
						break
					}
				}
			}

			if tasksChanged {
				// Remove PR ID from tasks no longer linked (without unlinking tasks from milestones).
				for oldID := range oldSet {
					if !newSet[oldID] {
						if t, err := s.store.GetTask(oldID); err == nil {
							filtered := make([]string, 0, len(t.PullRequests))
							for _, prID := range t.PullRequests {
								if prID != latest.ID {
									filtered = append(filtered, prID)
								}
							}
							t.PullRequests = filtered
							if err := s.store.SaveTask(*t); err != nil {
								return err
							}
							if tp, err := s.store.GetTaskPath(t.ID); err == nil {
								commitPaths = append(commitPaths, tp)
							}
						}
					}
				}

				// Add PR ID to newly linked tasks.
				for _, newID := range resolvedIDs {
					if !oldSet[newID] {
						if t, err := s.store.GetTask(newID); err == nil {
							already := false
							for _, prID := range t.PullRequests {
								if prID == latest.ID {
									already = true
									break
								}
							}
							if !already {
								t.PullRequests = append(t.PullRequests, latest.ID)
								if err := s.store.SaveTask(*t); err != nil {
									return err
								}
								if tp, err := s.store.GetTaskPath(t.ID); err == nil {
									commitPaths = append(commitPaths, tp)
								}
							}
						}
					}
				}

				latest.Tasks = resolvedIDs
				if err := s.store.SavePullRequest(*latest); err != nil {
					return err
				}
				_, _ = s.store.EnsurePullRequestMarkdown(latest.ID, latest.BaseBranch, latest.HeadBranch, latest.Status, latest.SourceRepo, latest.DestRepo, latest.Tasks, latest.Description, false)
			}
		}

		reloaded, err := s.store.GetPullRequest(pr.ID)
		if err != nil {
			return err
		}
		updated = reloaded
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: update pullrequest [%s] - %s -> %s", reloaded.Slug, reloaded.HeadBranch, reloaded.BaseBranch))
		return nil
	})
	if err != nil {
		switch {
		case notFound:
			writeError(w, http.StatusNotFound, err.Error())
		case badReq:
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleUpdatePullRequestStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req statusUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	status := normalizeStatus(req.Status)
	if !models.IsValidStatus(status, models.ValidPullRequestStatuses) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid pull request status %q", req.Status))
		return
	}

	var updated *models.PullRequest
	var notFound bool
	err := s.withWriteLock(func() error {
		if err := s.store.UpdatePullRequestStatus(id, status); err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		pr, err := s.store.GetPullRequest(id)
		if err != nil {
			return err
		}
		updated = pr
		var paths []string
		if p, err := s.store.GetPullRequestPath(pr.ID); err == nil {
			paths = append(paths, p)
		}
		if mdp, err := s.store.GetPullRequestMarkdownPath(pr.ID); err == nil {
			paths = append(paths, mdp)
		}
		s.maybeAutoCommit(paths, fmt.Sprintf("boards: pullrequest [%s] status -> %s", pr.Slug, pr.Status))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeletePullRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var notFound bool
	err := s.withWriteLock(func() error {
		pr, err := s.store.GetPullRequest(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		var commitPaths []string
		if p, err := s.store.GetPullRequestPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		if mdp, err := s.store.GetPullRequestMarkdownPath(pr.ID); err == nil {
			if _, statErr := os.Stat(mdp); statErr == nil {
				commitPaths = append(commitPaths, mdp)
			}
		}
		for _, tID := range pr.Tasks {
			if tp, err := s.store.GetTaskPath(tID); err == nil {
				commitPaths = append(commitPaths, tp)
			}
		}
		if err := s.store.DeletePR(pr.ID); err != nil {
			return err
		}
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: delete pullrequest [%s]", pr.Slug))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetPullRequestMarkdown(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	pr, err := s.store.GetPullRequest(id)
	if err != nil {
		code := http.StatusInternalServerError
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	mdPath, err := s.store.GetPullRequestMarkdownPath(pr.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	b, err := os.ReadFile(mdPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, markdownSidecarResponse{Exists: false, Path: mdPath, Content: ""})
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, markdownSidecarResponse{Exists: true, Path: mdPath, Content: string(b)})
}

func (s *Server) handleSavePullRequestMarkdown(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req saveMarkdownRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}

	var resp pullRequestDetailResponse
	var notFound bool
	err := s.withWriteLock(func() error {
		pr, err := s.store.GetPullRequest(id)
		if err != nil {
			notFound = isNotFoundErr(err)
			return err
		}
		mdPath, err := s.store.GetPullRequestMarkdownPath(pr.ID)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(mdPath), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(mdPath, []byte(req.Content), 0644); err != nil {
			return err
		}
		if err := s.store.ParsePullRequestMarkdown(pr.ID); err != nil {
			return err
		}

		reloaded, err := s.store.GetPullRequest(pr.ID)
		if err != nil {
			return err
		}
		history, _ := s.store.GetPullRequestHistory(pr.ID)
		resp = pullRequestDetailResponse{
			PullRequest:     *reloaded,
			History:         history,
			MarkdownExists:  true,
			MarkdownPath:    mdPath,
			MarkdownContent: req.Content,
		}
		var commitPaths []string
		if p, err := s.store.GetPullRequestPath(pr.ID); err == nil {
			commitPaths = append(commitPaths, p)
		}
		commitPaths = append(commitPaths, mdPath)
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("boards: update pullrequest markdown [%s]", reloaded.Slug))
		return nil
	})
	if err != nil {
		code := http.StatusInternalServerError
		if notFound {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Links ---

type linkRequest struct {
	Child  string `json:"child"`
	Parent string `json:"parent"`
}

func (s *Server) handleLinkEntities(w http.ResponseWriter, r *http.Request) {
	var req linkRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	if strings.TrimSpace(req.Child) == "" || strings.TrimSpace(req.Parent) == "" {
		writeError(w, http.StatusBadRequest, "child and parent are required")
		return
	}

	err := s.withWriteLock(func() error {
		if err := s.store.LinkEntities(req.Child, req.Parent); err != nil {
			return err
		}
		var commitPaths []string
		if c, err := s.store.ResolveEntity(req.Child); err == nil {
			commitPaths = append(commitPaths, c.Path)
			if c.Type == store.TypePullRequest {
				if mdp, err := s.store.GetPullRequestMarkdownPath(c.ID); err == nil {
					commitPaths = append(commitPaths, mdp)
				}
			}
		}
		if p, err := s.store.ResolveEntity(req.Parent); err == nil {
			commitPaths = append(commitPaths, p.Path)
		}
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("metaboard: link %s to %s", req.Child, req.Parent))
		return nil
	})
	if err != nil {
		code := http.StatusBadRequest
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "linked"})
}

func (s *Server) handleUnlinkEntity(w http.ResponseWriter, r *http.Request) {
	child := r.PathValue("child")
	err := s.withWriteLock(func() error {
		var commitPaths []string
		if c, err := s.store.ResolveEntity(child); err == nil {
			commitPaths = append(commitPaths, c.Path)
			if c.Type == store.TypeTask {
				if mID, _ := s.findTaskMilestone(c.ID); mID != "" {
					if mp, err := s.store.GetMilestonePath(mID); err == nil {
						commitPaths = append(commitPaths, mp)
					}
				}
			} else if c.Type == store.TypePullRequest {
				if mdp, err := s.store.GetPullRequestMarkdownPath(c.ID); err == nil {
					commitPaths = append(commitPaths, mdp)
				}
				if pr, err := s.store.GetPullRequest(c.ID); err == nil {
					for _, tID := range pr.Tasks {
						if tp, err := s.store.GetTaskPath(tID); err == nil {
							commitPaths = append(commitPaths, tp)
						}
					}
				}
			}
		}
		if err := s.store.UnlinkEntity(child); err != nil {
			return err
		}
		s.maybeAutoCommit(commitPaths, fmt.Sprintf("metaboard: unlink %s", child))
		return nil
	})
	if err != nil {
		code := http.StatusBadRequest
		if isNotFoundErr(err) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "unlinked"})
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
