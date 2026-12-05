// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 The MetaBoard authors

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gotunix.net/metaboard/internal/models"
	"gotunix.net/metaboard/internal/store"
)

func setupTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st := store.NewStore(dir)
	if err := st.Initialize(dir); err != nil {
		t.Fatalf("failed to initialize temp store: %v", err)
	}
	srv, err := NewServer(Config{
		Store: st,
		Host:  DefaultHost,
		Port:  0,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	return srv, st
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestValidateBindHost(t *testing.T) {
	tests := []struct {
		host        string
		allowRemote bool
		wantErr     bool
	}{
		{"127.0.0.1", false, false},
		{"::1", false, false},
		{"localhost", false, false},
		{"0.0.0.0", false, true},
		{"192.168.1.5", false, true},
		{"", false, true},
		{"0.0.0.0", true, false},
		{"192.168.1.5", true, false},
	}
	for _, tt := range tests {
		err := ValidateBindHost(tt.host, tt.allowRemote)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateBindHost(%q, %t) err=%v, wantErr=%t", tt.host, tt.allowRemote, err, tt.wantErr)
		}
	}
}

func TestStaticAssetsAndSecurityHeaders(t *testing.T) {
	srv, _ := setupTestServer(t)

	for _, path := range []string{"/", "/styles.css", "/app.js"} {
		rec := doJSON(t, srv.Handler(), http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d; want 200", path, rec.Code)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s missing X-Content-Type-Options header", path)
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("GET %s missing X-Frame-Options header", path)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("GET %s missing Content-Security-Policy header", path)
		}
		if path == "/" {
			body := rec.Body.String()
			for _, marker := range []string{"Agile Board", "Data Grid", "editor-drawer", "sidebar"} {
				if !strings.Contains(body, marker) {
					t.Errorf("GET / missing expected UI marker %q", marker)
				}
			}
		}
		if path == "/styles.css" {
			css := rec.Body.String()
			for _, marker := range []string{"Plus Jakarta Sans", "JetBrains Mono", "--zinc-950", "--emerald-500", "--cyan-400"} {
				if !strings.Contains(css, marker) {
					t.Errorf("GET /styles.css missing expected Crucible theme marker %q", marker)
				}
			}
		}
	}
}

func TestAgileStatusTransitionsAndFieldPreservation(t *testing.T) {
	srv, st := setupTestServer(t)
	h := srv.Handler()

	// Create milestone, task linked to milestone, and PR linked to task
	rec := doJSON(t, h, http.MethodPost, "/api/milestones", map[string]any{
		"title": "Core Milestone",
		"slug":  "core-ms",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create milestone failed: %d %s", rec.Code, rec.Body.String())
	}
	var ms models.Milestone
	_ = json.Unmarshal(rec.Body.Bytes(), &ms)

	rec = doJSON(t, h, http.MethodPost, "/api/tasks", map[string]any{
		"title":     "Board Card Task",
		"slug":      "card-1",
		"priority":  "HIGH",
		"type":      "FEATURE",
		"milestone": ms.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", rec.Code, rec.Body.String())
	}
	var task models.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &task)

	rec = doJSON(t, h, http.MethodPost, "/api/pullrequests", map[string]any{
		"slug":        "pr-preserve",
		"head_branch": "feat/card",
		"base_branch": "main",
		"description": "Initial PR desc",
		"tasks":       []string{task.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create PR failed: %d %s", rec.Code, rec.Body.String())
	}
	var pr models.PullRequest
	_ = json.Unmarshal(rec.Body.Bytes(), &pr)

	// 1. Move task across all valid Agile Board status columns and verify version history grows
	for _, status := range []string{"ACTIVE", "IN-PROGRESS", "COMPLETED", "CANCELLED"} {
		rec = doJSON(t, h, http.MethodPatch, "/api/tasks/"+task.ID+"/status", map[string]any{
			"status": status,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status move to %s failed: %d %s", status, rec.Code, rec.Body.String())
		}
	}
	hist, err := st.GetTaskHistory(task.ID)
	if err != nil {
		t.Fatalf("GetTaskHistory failed: %v", err)
	}
	if len(hist) < 5 {
		t.Fatalf("expected >= 5 task versions after column moves, got %d", len(hist))
	}
	if hist[len(hist)-1].Status != models.StatusCancelled {
		t.Fatalf("expected latest task status CANCELLED, got %s", hist[len(hist)-1].Status)
	}

	// 2. Edit milestone omitting unexposed tasks field -> linked tasks must be preserved
	rec = doJSON(t, h, http.MethodPut, "/api/milestones/"+ms.ID, map[string]any{
		"title":       "Core Milestone Renamed",
		"slug":        "core-ms",
		"status":      "ACTIVE",
		"description": "Updated description",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update milestone failed: %d %s", rec.Code, rec.Body.String())
	}
	reloadedMs, err := st.GetMilestone(ms.ID)
	if err != nil || len(reloadedMs.Tasks) != 1 || reloadedMs.Tasks[0] != task.ID {
		t.Fatalf("milestone edit did not preserve linked tasks: %+v (err=%v)", reloadedMs, err)
	}

	// 3. Edit task -> unexposed pull_requests field must be preserved
	rec = doJSON(t, h, http.MethodPut, "/api/tasks/"+task.ID, map[string]any{
		"title":       "Board Card Task Updated",
		"slug":        "card-1",
		"status":      "IN-PROGRESS",
		"priority":    "CRITICAL",
		"type":        "FEATURE",
		"description": "Updated task body",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update task failed: %d %s", rec.Code, rec.Body.String())
	}
	reloadedTask, err := st.GetTask(task.ID)
	if err != nil || len(reloadedTask.PullRequests) != 1 || reloadedTask.PullRequests[0] != pr.ID {
		t.Fatalf("task edit did not preserve pull_requests: %+v (err=%v)", reloadedTask, err)
	}

	// 4. Customize PR Markdown sidecar, then edit PR status without changing description -> custom MD preserved
	mdPath, _ := st.GetPullRequestMarkdownPath(pr.ID)
	customMD := "# Pull Request: feat/card → main\n- Dest Branch: main\n- Source Branch/Tag: feat/card\n- Source Repo: \n- Dest Repo: \n- Status: DRAFT\n- Tasks: card-1\n\n## Description\nInitial PR desc\n\n### Custom Checklist\n- [x] Keep this section\n"
	if err := os.WriteFile(mdPath, []byte(customMD), 0644); err != nil {
		t.Fatalf("write custom PR markdown: %v", err)
	}
	rec = doJSON(t, h, http.MethodPut, "/api/pullrequests/"+pr.ID, map[string]any{
		"slug":        "pr-preserve",
		"status":      "OPEN",
		"head_branch": "feat/card",
		"base_branch": "main",
		"description": "Initial PR desc",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update PR failed: %d %s", rec.Code, rec.Body.String())
	}
	afterMD, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("read PR markdown: %v", err)
	}
	if !strings.Contains(string(afterMD), "- Status: OPEN") || !strings.Contains(string(afterMD), "Keep this section") {
		t.Fatalf("expected PR markdown header updated and custom section preserved, got:\n%s", string(afterMD))
	}

	// 5. Validation errors return 400 Bad Request
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   map[string]any
	}{
		{"empty milestone title", http.MethodPut, "/api/milestones/" + ms.ID, map[string]any{"title": "   "}},
		{"empty milestone slug", http.MethodPut, "/api/milestones/" + ms.ID, map[string]any{"slug": "  "}},
		{"empty task title", http.MethodPut, "/api/tasks/" + task.ID, map[string]any{"title": ""}},
		{"empty task slug", http.MethodPut, "/api/tasks/" + task.ID, map[string]any{"slug": ""}},
		{"empty PR head_branch", http.MethodPut, "/api/pullrequests/" + pr.ID, map[string]any{"head_branch": "  "}},
		{"empty PR base_branch", http.MethodPut, "/api/pullrequests/" + pr.ID, map[string]any{"base_branch": ""}},
		{"invalid task status", http.MethodPatch, "/api/tasks/" + task.ID + "/status", map[string]any{"status": "BOGUS"}},
	} {
		rec := doJSON(t, h, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestCrossOriginProtectionRejectsCrossSitePost(t *testing.T) {
	srv, _ := setupTestServer(t)

	req := httptest.NewRequest(http.MethodPost, "/api/milestones", strings.NewReader(`{"title":"Evil"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site POST, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestMilestoneTaskPRWorkflow(t *testing.T) {
	srv, st := setupTestServer(t)
	h := srv.Handler()

	// 1. Create Milestone
	rec := doJSON(t, h, http.MethodPost, "/api/milestones", map[string]any{
		"title":       "v1.0 Launch",
		"slug":        "v1-launch",
		"status":      "ACTIVE",
		"description": "Initial release milestone",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create milestone failed: %d %s", rec.Code, rec.Body.String())
	}
	var ms models.Milestone
	if err := json.Unmarshal(rec.Body.Bytes(), &ms); err != nil {
		t.Fatalf("unmarshal milestone: %v", err)
	}
	if ms.Slug != "v1-launch" || ms.Status != models.StatusActive || ms.Version != 2 {
		t.Fatalf("unexpected milestone: %+v", ms)
	}

	// Reject invalid status
	rec = doJSON(t, h, http.MethodPatch, "/api/milestones/"+ms.ID+"/status", map[string]any{
		"status": "INVALID_STATUS",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid milestone status, got %d", rec.Code)
	}

	// 2. Create Task linked to milestone
	rec = doJSON(t, h, http.MethodPost, "/api/tasks", map[string]any{
		"title":       "Add web server",
		"slug":        "add-web",
		"status":      "IN-PROGRESS",
		"priority":    "HIGH",
		"type":        "FEATURE",
		"assigned_to": "dev1",
		"tags":        []string{"web", "api"},
		"description": "Implement local web UI",
		"milestone":   ms.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", rec.Code, rec.Body.String())
	}
	var task models.Task
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatalf("unmarshal task: %v", err)
	}
	if task.Status != models.StatusInProgress || task.Priority != "HIGH" || len(task.Tags) != 2 {
		t.Fatalf("unexpected task: %+v", task)
	}

	// Verify milestone cannot be deleted while task is linked (409 Conflict)
	rec = doJSON(t, h, http.MethodDelete, "/api/milestones/"+ms.ID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting milestone with linked task, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. Task status change -> COMPLETED sets CompletedAt and appends version history
	rec = doJSON(t, h, http.MethodPatch, "/api/tasks/"+task.ID+"/status", map[string]any{
		"status": "COMPLETED",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update task status failed: %d %s", rec.Code, rec.Body.String())
	}
	var completedTask models.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &completedTask)
	if completedTask.Status != models.StatusCompleted || completedTask.CompletedAt == "" {
		t.Fatalf("expected completed task with CompletedAt, got %+v", completedTask)
	}

	// 4. Task plan sidecar: initially missing -> init -> edit -> verify persisted on disk
	rec = doJSON(t, h, http.MethodGet, "/api/tasks/"+task.ID+"/plan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get task plan failed: %d", rec.Code)
	}
	var planResp markdownSidecarResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &planResp)
	if planResp.Exists {
		t.Fatalf("expected plan not to exist before init")
	}

	rec = doJSON(t, h, http.MethodPost, "/api/tasks/"+task.ID+"/plan/init", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("init task plan failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &planResp)
	if !planResp.Exists || !strings.Contains(planResp.Content, task.Slug) {
		t.Fatalf("expected initialized plan containing slug %q, got %+v", task.Slug, planResp)
	}

	rec = doJSON(t, h, http.MethodPut, "/api/tasks/"+task.ID+"/plan", map[string]any{
		"content": "# Custom Plan\n- Step 1\n",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save task plan failed: %d %s", rec.Code, rec.Body.String())
	}
	planPath, _ := st.GetTaskPlanPath(task.ID)
	diskPlan, err := os.ReadFile(planPath)
	if err != nil || string(diskPlan) != "# Custom Plan\n- Step 1\n" {
		t.Fatalf("disk plan mismatch: err=%v content=%q", err, string(diskPlan))
	}

	// 5. Create Pull Request linked to task
	rec = doJSON(t, h, http.MethodPost, "/api/pullrequests", map[string]any{
		"slug":        "pr-web",
		"head_branch": "feat/web",
		"base_branch": "development",
		"source_repo": "local",
		"dest_repo":   "local",
		"status":      "OPEN",
		"description": "Add local web UI",
		"tasks":       []string{task.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create PR failed: %d %s", rec.Code, rec.Body.String())
	}
	var pr models.PullRequest
	_ = json.Unmarshal(rec.Body.Bytes(), &pr)
	if pr.Status != models.StatusOpen || len(pr.Tasks) != 1 || pr.Tasks[0] != task.ID {
		t.Fatalf("unexpected PR: %+v", pr)
	}

	// 6. Edit PR to unlink task: verify task stays linked to its milestone!
	rec = doJSON(t, h, http.MethodPut, "/api/pullrequests/"+pr.ID, map[string]any{
		"description": "Updated PR description",
		"tasks":       []string{},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update PR failed: %d %s", rec.Code, rec.Body.String())
	}
	reloadedMilestone, err := st.GetMilestone(ms.ID)
	if err != nil || len(reloadedMilestone.Tasks) != 1 || reloadedMilestone.Tasks[0] != task.ID {
		t.Fatalf("task should remain linked to milestone after unlinking from PR: %+v (err=%v)", reloadedMilestone, err)
	}
	reloadedTask, err := st.GetTask(task.ID)
	if err != nil || len(reloadedTask.PullRequests) != 0 {
		t.Fatalf("task PullRequests should be empty after PR unlink: %+v", reloadedTask)
	}

	// 7. Edit PR Markdown sidecar & verify ParsePullRequestMarkdown syncs back to JSON
	updatedMD := `# Pull Request: feat/web-v2 → development
- Dest Branch: main
- Source Branch/Tag: feat/web-v2
- Source Repo: local-src
- Dest Repo: local-dst
- Status: MERGED
- Tasks: add-web

## Description
Synced from web markdown editor.
`
	rec = doJSON(t, h, http.MethodPut, "/api/pullrequests/"+pr.ID+"/markdown", map[string]any{
		"content": updatedMD,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("save PR markdown failed: %d %s", rec.Code, rec.Body.String())
	}
	var prDetail pullRequestDetailResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &prDetail)
	if prDetail.PullRequest.Status != models.StatusMerged ||
		prDetail.PullRequest.BaseBranch != "main" ||
		prDetail.PullRequest.HeadBranch != "feat/web-v2" ||
		prDetail.PullRequest.Description != "Synced from web markdown editor." {
		t.Fatalf("PR markdown did not sync to JSON: %+v", prDetail.PullRequest)
	}

	// 8. Board endpoint exposes only implemented entities and valid statuses
	rec = doJSON(t, h, http.MethodGet, "/api/board", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get board failed: %d %s", rec.Code, rec.Body.String())
	}
	var board boardResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &board)
	if len(board.Milestones) != 1 || len(board.Tasks) != 1 || len(board.PullRequests) != 1 {
		t.Fatalf("unexpected board counts: m=%d t=%d pr=%d", len(board.Milestones), len(board.Tasks), len(board.PullRequests))
	}

	// 9. Delete PR, delete Task, then delete Milestone
	if rec := doJSON(t, h, http.MethodDelete, "/api/pullrequests/"+pr.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete PR failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, h, http.MethodDelete, "/api/tasks/"+task.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete task failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(planPath); !os.IsNotExist(err) {
		t.Fatalf("expected task plan markdown to be deleted with task")
	}
	if rec := doJSON(t, h, http.MethodDelete, "/api/milestones/"+ms.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete milestone failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestServeGracefulShutdown(t *testing.T) {
	srv, _ := setupTestServer(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ctx, ln)
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/api/board")
	if err != nil {
		cancel()
		t.Fatalf("HTTP GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Serve returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not shut down cleanly")
	}
}
