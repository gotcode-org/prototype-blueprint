// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 The MetaBoard authors

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"gotunix.net/metaboard/internal/store"
	"gotunix.net/metaboard/internal/ui"
	"gotunix.net/metaboard/internal/web"
)

var (
	webHost        string
	webPort        int
	webAllowRemote bool
	webAutoCommit  bool
)

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "Start the local MetaBoard web interface",
	Long: `Start a local HTTP web interface for viewing and editing milestones, tasks,
pull requests, and Markdown sidecars. Binds to 127.0.0.1 by default.`,
	Run: func(cmd *cobra.Command, args []string) {
		if err := web.ValidateBindHost(webHost, webAllowRemote); err != nil {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: %v", err)))
			os.Exit(1)
		}

		st := store.NewStore(dataDir)
		root, err := st.GetDataRoot()
		if err != nil {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: %v", err)))
			os.Exit(1)
		}

		srv, err := web.NewServer(web.Config{
			Store:       st,
			Host:        webHost,
			Port:        webPort,
			AllowRemote: webAllowRemote,
			AutoCommit:  webAutoCommit,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: %v", err)))
			os.Exit(1)
		}

		addr := net.JoinHostPort(webHost, fmt.Sprintf("%d", webPort))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: failed to listen on %s: %v", addr, err)))
			os.Exit(1)
		}

		displayAddr := ln.Addr().String()
		if webAllowRemote {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Yellow).Bold(true).Render("Warning: --allow-remote is enabled; MetaBoard web UI has no authentication."))
		}
		fmt.Println(ui.BoldStyle.Foreground(ui.Green).Render(fmt.Sprintf("✔ MetaBoard web UI listening on http://%s", displayAddr)))
		fmt.Printf("  Data root:   %s\n", root)
		fmt.Printf("  Auto-commit: %t\n", webAutoCommit)
		fmt.Println("  Press Ctrl+C to stop.")

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		if err := srv.Serve(ctx, ln); err != nil {
			fmt.Fprintln(os.Stderr, lipgloss.NewStyle().Foreground(ui.Red).Render(fmt.Sprintf("Error: %v", err)))
			os.Exit(1)
		}
	},
}

func init() {
	webCmd.Flags().StringVar(&webHost, "host", web.DefaultHost, "Host/IP address to bind (loopback only unless --allow-remote is set)")
	webCmd.Flags().IntVar(&webPort, "port", web.DefaultPort, "TCP port to listen on (0 for ephemeral port)")
	webCmd.Flags().BoolVar(&webAllowRemote, "allow-remote", false, "Allow binding to non-loopback interfaces (unsafe on untrusted networks)")
	webCmd.Flags().BoolVar(&webAutoCommit, "auto-commit", false, "Automatically git-commit modified board files on writes")
	webCmd.SetHelpFunc(ui.HandleHelp)
	webCmd.SetUsageFunc(ui.HandleUsage)
	rootCmd.AddCommand(webCmd)
}
