// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	platform "jazo.ai/platform"
	"jazo.ai/platform/internal/installer"
	"jazo.ai/platform/internal/state"
)

// newUpgradeDeps builds the installer collaborators; tests replace it.
var newUpgradeDeps = installer.RealDeps

func newUpgradeCmd(version string) *cobra.Command {
	var to, coreDir, cluster string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:           "upgrade",
		Short:         "Met à niveau la plateforme vers la version de ce binaire",
		Args:          positional(),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if to != "" && to != version {
				return usageError(cmd, fmt.Errorf("ce binaire livre la version %s ; téléchargez le CLI %s pour cette mise à niveau", version, to))
			}
			return reportErrors(func(cmd *cobra.Command, _ []string) error {
				return runUpgrade(cmd, version, cluster, coreDir, timeout)
			})(cmd, nil)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "version visée (doit être celle de ce binaire)")
	cmd.Flags().StringVar(&coreDir, "platform-core-dir", "", "répertoire platform-core à utiliser au lieu de la version embarquée (développement)")
	cmd.Flags().DurationVar(&timeout, "timeout", 20*time.Minute, "délai maximal de réconciliation par Flux")
	addClusterFlag(cmd, &cluster)
	return cmd
}

func runUpgrade(cmd *cobra.Command, version, cluster, coreDir string, timeout time.Duration) error {
	st, err := state.Load(cluster)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("aucun cluster %s : lancez `jazo install`", cluster)
	}
	if err != nil {
		return err
	}
	cfg := installer.ConfigFromState(st)
	var src fs.FS = platform.PlatformCore
	root := "platform-core"
	if coreDir != "" {
		src, root = os.DirFS(coreDir), "."
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	inst := &installer.Installer{
		Cfg:        cfg,
		Version:    version,
		Source:     src,
		SourceRoot: root,
		Timeout:    timeout,
		Deps:       newUpgradeDeps(cfg, cmd.OutOrStdout()),
	}
	if err := inst.Upgrade(ctx); err != nil {
		return fmt.Errorf("échec de la mise à niveau : %w", err)
	}
	return nil
}
