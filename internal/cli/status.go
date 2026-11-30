// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/installer"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/state"
)

func newStatusCmd() *cobra.Command {
	var name, legacyName string
	var showSecrets bool
	cmd := &cobra.Command{
		Use:           "status",
		Short:         "Affiche l'état de la plateforme installée",
		Args:          positional(),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := cmd.Flags()
			if f.Changed("name") {
				if f.Changed("cluster") {
					err := errors.New("--name (obsolète) et --cluster ne peuvent pas être utilisés ensemble : utilisez --cluster")
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Erreur : %v\n", err)
					return err
				}
				name = legacyName
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Avertissement : --name est obsolète, utilisez --cluster")
			}
			if err := runStatus(cmd, name, showSecrets); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Erreur : %v\n", err)
				return err
			}
			return nil
		},
	}
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVar(&legacyName, "name", "jazo", "nom du cluster (obsolète : utilisez --cluster)")
	_ = cmd.Flags().MarkDeprecated("name", "utilisez --cluster")
	// pflag's English deprecation notice would go to stdout when an output is
	// set; RunE prints a French one on stderr instead.
	cmd.Flags().SetOutput(io.Discard)
	cmd.Flags().BoolVar(&showSecrets, "show-secrets", false, "affiche le mot de passe administrateur de Keycloak")
	return cmd
}

func runStatus(cmd *cobra.Command, name string, showSecrets bool) error {
	out := cmd.OutOrStdout()
	ctx := cmd.Context()
	st, err := loadState(name)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Cluster %s (profil %s, platform-core %s)\n", st.Name, st.Profile, st.PlatformCoreVersion)
	if st.Profile == "cloud" {
		_, _ = fmt.Fprintf(out, "  domaine  %s, registre %s\n", st.Domain, st.Registry)
	}
	for _, k := range []string{"api", "auth", "grafana", "chat"} {
		if e := st.Endpoints[k]; e != "" { // chat: clusters installed before J2d
			_, _ = fmt.Fprintf(out, "  %-8s %s\n", k, e)
		}
	}

	kc, err := newKubeClient(st.Kubeconfig)
	if err != nil {
		return fmt.Errorf("connexion au cluster : %w", err)
	}
	statuses, err := flux.ListStatuses(ctx, kc)
	if err != nil {
		return fmt.Errorf("lecture des ressources Flux : %w", err)
	}
	_, _ = fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TYPE\tESPACE\tNOM\tPRÊT\tRAISON")
	for _, s := range statuses {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Kind, s.Namespace, s.Name, fluxReady(s), s.Reason)
	}
	_ = tw.Flush()

	_, _ = fmt.Fprintln(out)
	if models, err := listModels(cmd, st); err != nil {
		_, _ = fmt.Fprintf(out, "Modèles : indisponibles (%v)\n", err)
	} else {
		_, _ = fmt.Fprintf(out, "Modèles : %s\n", strings.Join(models, ", "))
	}

	printGPU(ctx, out, kc)
	printProduct(cmd, st)

	if showSecrets {
		pw, err := kc.ReadSecretKey(ctx, "jazo-auth", "keycloak-admin", "password")
		if err != nil {
			return fmt.Errorf("lecture du mot de passe Keycloak : %w", err)
		}
		_, _ = fmt.Fprintf(out, "\nKeycloak (SSO Grafana et interface de chat) : utilisateur admin, mot de passe %s\n", pw)
	}
	return nil
}

// newKubeClient is a variable so tests can inject a fake cluster.
var newKubeClient = kube.NewClient

// printProduct prints the tenants and the deployed models; an unreachable
// product API (CRDs absent, say) is reported without failing the command.
func printProduct(cmd *cobra.Command, st *state.Cluster) {
	out := cmd.OutOrStdout()
	ctx := cmd.Context()
	var tenants []v1alpha1.Tenant
	var mds []v1alpha1.ModelDeployment
	c, err := newProductClient(st.Kubeconfig)
	if err == nil {
		tenants, err = c.ListTenants(ctx)
	}
	if err == nil {
		mds, err = c.ListModelDeployments(ctx)
	}
	if product.NotInstalled(err) {
		err = errNotInstalled
	}
	if err != nil {
		_, _ = fmt.Fprintf(out, "\nLocataires et modèles déployés : indisponibles (%v)\n", err)
		return
	}

	_, _ = fmt.Fprintln(out, "\nLocataires")
	if len(tenants) == 0 {
		_, _ = fmt.Fprintln(out, "Aucun locataire.")
	} else {
		t := newTable(out, "NOM", "PRÊT", "QUOTA", "USAGE", "BLOQUÉ")
		for i := range tenants {
			tn := &tenants[i]
			blocked := "non"
			if quotaExceeded(tn) {
				blocked = "bloqué (quota atteint)"
			}
			t.row(tn.Name, readyText(tn.Status.Conditions), quotaText(tn.Spec.TokenQuotaPerMonth), fmt.Sprint(tn.Status.Usage.Tokens), blocked)
		}
		t.flush()
	}

	_, _ = fmt.Fprintln(out, "\nModèles déployés")
	if len(mds) == 0 {
		_, _ = fmt.Fprintln(out, "Aucun modèle déployé.")
		return
	}
	t := newTable(out, "NOM", "ESPACE", "PHASE", "RÉPLICAS", "ALIAS", "CONFLIT")
	for i := range mds {
		md := &mds[i]
		_, conflict := aliasConflict(md)
		t.row(md.Name, md.Namespace, orDash(md.Status.Phase), replicasText(md), orDash(strings.Join(md.Spec.Aliases, ",")), yesNo(conflict))
	}
	t.flush()
	printWaitingForGPU(out, mds)
}

func listModels(cmd *cobra.Command, st *state.Cluster) ([]string, error) {
	key, err := os.ReadFile(st.AdminKeyPath)
	if err != nil {
		return nil, err
	}
	// No CA file: Let's Encrypt prod, trusted through the system roots.
	var ca []byte
	if st.CACertPath != "" {
		if ca, err = os.ReadFile(st.CACertPath); err != nil {
			return nil, err
		}
	}
	hc, err := installer.HTTPClientWithCA(ca)
	if err != nil {
		return nil, err
	}
	c := &litellm.Client{BaseURL: st.Endpoints["api"], Key: strings.TrimSpace(string(key)), HTTP: hc}
	return c.Models(cmd.Context())
}

// fluxReady is the PRÊT column of a Flux object. Flux takes every object
// through Progressing, and its dependents through DependencyNotReady, at
// each interval: on a healthy platform a listing catches some of them there
// for a few seconds a minute. Those read "en cours"; "non" is kept for an
// object that failed or is stalled.
func fluxReady(s flux.Status) string {
	switch {
	case s.Ready:
		return "oui"
	case s.Reconciling():
		return "en cours"
	}
	return "non"
}
