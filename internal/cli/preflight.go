// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"errors"
	"fmt"
	"net"

	"github.com/spf13/cobra"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/execx"
	"jazo.ai/platform/internal/preflight"
)

func newPreflightCmd() *cobra.Command {
	var cfgPath, profile string
	cmd := &cobra.Command{
		Use:           "preflight",
		Short:         "Vérifie les prérequis de la machine avant l'installation",
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(cfgPath, profile)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Configuration invalide : %v\n", err)
				return err
			}
			checks := preflight.Checks(cfg, execx.NewRunner(), net.Listen)
			results, ok := preflight.RunAll(cmd.Context(), checks)
			preflight.Render(cmd.OutOrStdout(), results)
			if !ok {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Préflight échoué : corrigez les points ci-dessus.")
				return errors.New("préflight échoué")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "chemin du fichier de configuration (optionnel)")
	cmd.Flags().StringVar(&profile, "profile", string(config.ProfileLocal), "profil utilisé si --config est absent")
	return cmd
}
