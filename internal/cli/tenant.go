// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"bufio"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

func newTenantCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "tenant", Short: "Gère les locataires"}
	cmd.AddCommand(newTenantCreateCmd(), newTenantListCmd(), newTenantDeleteCmd())
	return cmd
}

func newTenantCreateCmd() *cobra.Command {
	var name, display, gpu string
	var quota int64
	var models, groups []string
	cmd := productCmd("create <nom>", "Crée un locataire et attend qu'il soit prêt", positional("nom"),
		func(cmd *cobra.Command, args []string) error {
			tn := args[0]
			if err := product.ValidTenantName(tn); err != nil {
				return err
			}
			spec := v1alpha1.TenantSpec{DisplayName: display, TokenQuotaPerMonth: quota, AllowedModels: models, OIDCGroups: groups}
			if quota < 0 {
				return fmt.Errorf("quota de jetons invalide : %d", quota)
			}
			if gpu != "" {
				q, err := resource.ParseQuantity(gpu)
				if err != nil {
					return fmt.Errorf("quota GPU invalide « %s » : %w", gpu, err)
				}
				spec.GPUQuota = q
			}
			c, err := productClient(name)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			switch _, err := c.GetTenant(ctx, tn); {
			case err == nil:
				return fmt.Errorf("le locataire %s existe déjà", tn)
			case !apierrors.IsNotFound(err):
				return err
			}
			if err := c.ApplyTenant(ctx, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: tn}, Spec: spec}); err != nil {
				return fmt.Errorf("application du locataire %s : %w", tn, err)
			}
			got, err := c.WaitTenantReady(ctx, tn, productTimeouts.TenantReady)
			if err != nil {
				var conds []metav1.Condition
				if got != nil {
					conds = got.Status.Conditions
				}
				return waitError(err, "le locataire n'est pas prêt", productTimeouts.TenantReady, conds)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Locataire %s créé (espace de noms %s)\n", tn, product.TenantNamespace(tn))
			return nil
		})
	addClusterFlag(cmd, &name)
	f := cmd.Flags()
	f.StringVar(&display, "display-name", "", "nom affiché du locataire")
	f.Int64Var(&quota, "token-quota", 0, "quota mensuel de jetons (0 = illimité)")
	f.StringVar(&gpu, "gpu-quota", "", "quota de GPU, par exemple 1 ou 0.5")
	f.StringSliceVar(&models, "models", nil, "modèles autorisés, séparés par des virgules")
	f.StringArrayVar(&groups, "oidc-group", nil, "groupe Keycloak rattaché au locataire (répétable ; sans effet en J2a)")
	return cmd
}

func newTenantListCmd() *cobra.Command {
	var name string
	cmd := productCmd("list", "Liste les locataires", positional(), func(cmd *cobra.Command, _ []string) error {
		c, err := productClient(name)
		if err != nil {
			return err
		}
		tenants, err := c.ListTenants(cmd.Context())
		if err != nil {
			return fmt.Errorf("lecture des locataires : %w", err)
		}
		out := cmd.OutOrStdout()
		if len(tenants) == 0 {
			_, _ = fmt.Fprintln(out, "Aucun locataire.")
			return nil
		}
		t := newTable(out, "NOM", "AFFICHAGE", "PRÊT", "QUOTA JETONS/MOIS", "USAGE DU MOIS", "BLOQUÉ")
		for i := range tenants {
			tn := &tenants[i]
			blocked := "non"
			if quotaExceeded(tn) {
				blocked = "oui (quota atteint)"
			}
			t.row(tn.Name, orDash(tn.Spec.DisplayName), readyText(tn.Status.Conditions),
				quotaText(tn.Spec.TokenQuotaPerMonth), fmt.Sprint(tn.Status.Usage.Tokens), blocked)
		}
		t.flush()
		// storePrompts has no effect: the operator says so in the PromptStorage condition.
		first := true
		for i := range tenants {
			c := meta.FindStatusCondition(tenants[i].Status.Conditions, v1alpha1.ConditionPromptStorage)
			if c == nil {
				continue
			}
			if first {
				_, _ = fmt.Fprintln(out)
				first = false
			}
			_, _ = fmt.Fprintf(out, "Note (locataire %s) : %s\n", tenants[i].Name, c.Message)
		}
		return nil
	})
	addClusterFlag(cmd, &name)
	return cmd
}

func newTenantDeleteCmd() *cobra.Command {
	var name string
	var yes, force bool
	cmd := productCmd("delete <nom>", "Supprime un locataire, ses clés et ses modèles", positional("nom"),
		func(cmd *cobra.Command, args []string) error {
			tn := args[0]
			if tn == product.DefaultTenant && !force {
				return fmt.Errorf("le locataire %s porte la clé d'administration de la plateforme ; ajoutez --force pour le supprimer", tn)
			}
			if tn == product.ChatTenant && !force {
				return fmt.Errorf("le locataire %s porte la clé de l'interface de chat : le supprimer coupe l'accès aux modèles de tous les utilisateurs du chat jusqu'au prochain `jazo install` ou `jazo upgrade`, qui le recréent ; ajoutez --force pour le supprimer", tn)
			}
			c, err := productClient(name)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if _, err := c.GetTenant(ctx, tn); apierrors.IsNotFound(err) {
				return fmt.Errorf("locataire inconnu : %s", tn)
			} else if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !yes {
				_, _ = fmt.Fprintf(out, "Supprimer le locataire %s et toutes ses clés et modèles ? (o/N) ", tn)
				ok, err := confirmed(cmd)
				if err != nil {
					_, _ = fmt.Fprintln(out)
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "Suppression annulée.")
					return nil
				}
			}
			if err := c.DeleteTenant(ctx, tn); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("suppression du locataire %s : %w", tn, err)
			}
			obj := &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: tn}}
			if err := c.WaitGone(ctx, obj, productTimeouts.TenantGone); err != nil {
				return goneError(err, "le locataire "+tn, productTimeouts.TenantGone, "jazo.ai/tenant")
			}
			_, _ = fmt.Fprintf(out, "Locataire %s supprimé\n", tn)
			return nil
		})
	addClusterFlag(cmd, &name)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "supprime sans demander de confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "autorise la suppression des locataires default et chat")
	return cmd
}

// confirmed reads one answer line on stdin: "o" or "oui" confirms. A stdin
// closed before any answer (a non-interactive run) is an error.
func confirmed(cmd *cobra.Command) (bool, error) {
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return false, errors.New("confirmation impossible : ajoutez --yes")
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "o", "oui":
		return true, nil
	}
	return false, nil
}
