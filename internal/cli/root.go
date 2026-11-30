// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package cli defines the jazo command tree.
package cli

import "github.com/spf13/cobra"

// NewRootCmd builds the root `jazo` command.
func NewRootCmd(version string) *cobra.Command {
	root := &cobra.Command{
		Use:          "jazo",
		Short:        "Plateforme d'orchestration IA souveraine",
		SilenceUsage: true,
	}
	root.AddCommand(newVersionCmd(version))
	root.AddCommand(newPreflightCmd())
	root.AddCommand(newInstallCmd(version))
	root.AddCommand(newUpgradeCmd(version))
	root.AddCommand(newStatusCmd())
	root.AddCommand(newTenantCmd())
	root.AddCommand(newKeyCmd())
	root.AddCommand(newModelCmd())
	root.AddCommand(newChatCmd())
	root.AddCommand(newAuditCmd())
	root.AddCommand(newVerifyCmd(version))
	root.SetFlagErrorFunc(flagError)
	return root
}
