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
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/installer"
)

func newInstallCmd(version string) *cobra.Command {
	var cfgPath, profile, coreDir, kubeconfig string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:           "install",
		Short:         "Installe la plateforme JAZO (cluster k3d local, ou cluster fourni en profil cloud)",
		Args:          positional(),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigWithKubeconfig(cfgPath, profile, kubeconfig)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Configuration invalide : %v\n", err)
				return err
			}
			if coreDir == "" {
				coreDir = cfg.PlatformCore.Dir
			}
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
				Deps:       installer.RealDeps(cfg, cmd.OutOrStdout()),
			}
			if _, err := inst.Run(ctx); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "\nÉchec de l'installation : %v\n", err)
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "chemin du fichier de configuration (optionnel)")
	cmd.Flags().StringVar(&profile, "profile", string(config.ProfileLocal), "profil utilisé si --config est absent")
	cmd.Flags().StringVar(&coreDir, "platform-core-dir", "", "répertoire platform-core à utiliser au lieu de la version embarquée (développement)")
	cmd.Flags().DurationVar(&timeout, "timeout", 20*time.Minute, "délai maximal de réconciliation par Flux")
	cmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "kubeconfig du cluster fourni (profil cloud ; remplace « kubeconfig » de la configuration)")
	return cmd
}

// loadConfigWithKubeconfig is loadConfig with the kubeconfig of the cloud
// profile taken from --kubeconfig when given.
func loadConfigWithKubeconfig(cfgPath, profile, kubeconfig string) (*config.Config, error) {
	var overrides []func(*config.Config)
	if kubeconfig != "" {
		overrides = append(overrides, func(c *config.Config) { c.Kubeconfig = kubeconfig })
	}
	cfg, err := loadConfig(cfgPath, profile, overrides...)
	if err == nil && kubeconfig != "" && cfg.Profile != config.ProfileCloud {
		return nil, errors.New("--kubeconfig n'est accepté qu'en profil cloud (le profil local écrit son propre kubeconfig)")
	}
	return cfg, err
}

// loadConfig reads cfgPath when given, else the defaults of profile,
// applies the overrides, and validates the result.
func loadConfig(cfgPath, profile string, overrides ...func(*config.Config)) (*config.Config, error) {
	if cfgPath != "" {
		return config.Load(cfgPath, overrides...)
	}
	cfg := config.Default(config.Profile(profile))
	for _, o := range overrides {
		o(cfg)
	}
	cfg.Kubeconfig = config.ExpandHome(cfg.Kubeconfig)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}
