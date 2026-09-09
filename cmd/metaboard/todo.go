// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 The MetaBoard authors

package main

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"gotunix.net/metaboard/internal/ui"
)

var todoCmd = &cobra.Command{
	Use:   "todo [output_dir]",
	Short: "Generate TODO.md",
	Args:  cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		out := "."
		if len(args) > 0 {
			out = args[0]
		}
		if err := ui.GenerateTodo(out); err != nil {
			fmt.Println(lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: %v", err)))
		} else {
			fmt.Println(ui.BoldStyle.Foreground(ui.Green).Render("✔ TODO list generated successfully"))
		}
	},
}

func init() {
	todoCmd.SetHelpFunc(ui.HandleHelp)
	todoCmd.SetUsageFunc(ui.HandleUsage)
	rootCmd.AddCommand(todoCmd)
}
