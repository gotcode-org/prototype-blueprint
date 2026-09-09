// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 The MetaBoard authors

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gotunix.net/metaboard/internal/models"
	"gotunix.net/metaboard/internal/store"
)

func GenerateTodo(outputDir string) error {
	milestones, _ := store.ListMilestones()
	tasks, _ := store.ListTasks()

	todoFile := filepath.Join(outputDir, "TODO.md")
	f, err := os.Create(todoFile)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	_, _ = f.WriteString("# TODO\n\nThis file contains all tasks.\n\n")

	if len(tasks) == 0 {
		_, _ = f.WriteString("No tasks found! 🎉\n")
		return nil
	}

	// Group by milestone
	taskMap := make(map[string]models.Task)
	for _, t := range tasks {
		taskMap[t.ID] = t
	}

	handled := make(map[string]bool)

	// Helper to print a task with its description
	printTask := func(t models.Task) {
		createdAt := t.CreatedAt
		if len(createdAt) >= 10 {
			createdAt = createdAt[:10]
		}
		updatedAt := t.UpdatedAt
		if len(updatedAt) >= 10 {
			updatedAt = updatedAt[:10]
		}

		statusCheckbox := "[ ]"
		statusUpper := strings.ToUpper(t.Status)
		if statusUpper == "COMPLETED" || statusUpper == "DONE" {
			statusCheckbox = "[x]"
		} else if statusUpper == "IN PROGRESS" || statusUpper == "IN_PROGRESS" || statusUpper == "ACTIVE" {
			statusCheckbox = "[-]"
		}

		_, _ = fmt.Fprintf(f, "  %s - (%s) - %s [`%s`] (Created: %s, Updated: %s)\n", statusCheckbox, t.Slug, t.Title, t.Status, createdAt, updatedAt)
		if t.Description != "" {
			lines := strings.Split(t.Description, "\n")
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed != "" {
					// Remove existing list markers to standardize
					trimmed = strings.TrimPrefix(trimmed, "- ")
					trimmed = strings.TrimPrefix(trimmed, "* ")
					_, _ = fmt.Fprintf(f, "      - %s\n", trimmed)
				}
			}
		}
	}

	// List tasks by milestone
	for _, m := range milestones {
		var mTasks []models.Task
		for _, tID := range m.Tasks {
			if t, ok := taskMap[tID]; ok {
				mTasks = append(mTasks, t)
				handled[t.ID] = true
			}
		}

		if len(mTasks) > 0 {
			_, _ = fmt.Fprintf(f, "%s\n", m.Title)
			for _, t := range mTasks {
				printTask(t)
			}
			_, _ = f.WriteString("\n")
		}
	}

	// Unassigned tasks
	var unassignedTasks []models.Task
	for _, t := range tasks {
		if !handled[t.ID] {
			unassignedTasks = append(unassignedTasks, t)
		}
	}

	if len(unassignedTasks) > 0 {
		_, _ = f.WriteString("Unassigned / Backlog\n")
		for _, t := range unassignedTasks {
			printTask(t)
		}
		_, _ = f.WriteString("\n")
	}

	return nil
}
