// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

func newKeyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "key", Short: "Gère les clés d'API des locataires"}
	cmd.AddCommand(newKeyCreateCmd(), newKeyListCmd(), newKeyRevokeCmd())
	return cmd
}

// requireTenant checks the --tenant flag of the key commands.
func requireTenant(tenant string) error {
	if tenant == "" {
		return errors.New("--tenant est obligatoire")
	}
	return nil
}

func newKeyCreateCmd() *cobra.Command {
	var name, tenant, expires string
	var models []string
	cmd := productCmd("create <nom>", "Émet une clé d'API et l'affiche une seule fois", positional("nom"),
		func(cmd *cobra.Command, args []string) error {
			key := args[0]
			if err := requireTenant(tenant); err != nil {
				return err
			}
			secretName := product.KeySecretName(key)
			if err := checkName("de clé", key, secretName); err != nil {
				return err
			}
			spec := v1alpha1.ApiKeySpec{Name: key, Models: models}
			if expires != "" {
				day, err := time.Parse(time.DateOnly, expires)
				if err != nil {
					return fmt.Errorf("date d'expiration invalide « %s » (format AAAA-MM-JJ)", expires)
				}
				// The key stays valid through the whole day, in UTC.
				end := metav1.NewTime(day.Add(24*time.Hour - time.Second))
				if end.Before(&metav1.Time{Time: time.Now()}) {
					return fmt.Errorf("date d'expiration dans le passé : %s", expires)
				}
				spec.ExpiresAt = &end
			}
			c, err := productClient(name)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if _, err := c.GetTenant(ctx, tenant); apierrors.IsNotFound(err) {
				return fmt.Errorf("locataire inconnu : %s", tenant)
			} else if err != nil {
				return err
			}
			switch _, err := c.GetKey(ctx, tenant, key); {
			case err == nil:
				return fmt.Errorf("la clé %s existe déjà dans le locataire %s", key, tenant)
			case !apierrors.IsNotFound(err):
				return err
			}
			ns := product.TenantNamespace(tenant)
			ak := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: key}, Spec: spec}
			if err := c.ApplyKey(ctx, ak); err != nil {
				return fmt.Errorf("application de la clé %s/%s : %w", ns, key, err)
			}
			value, err := c.WaitKeySecret(ctx, ns, secretName, productTimeouts.KeySecret)
			if errors.Is(err, product.ErrTimeout) {
				return keyNotIssued(ctx, c, tenant, key)
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintln(out, strings.TrimSpace(string(value)))
			_, _ = fmt.Fprintf(out, "Conservez cette clé : elle n'est plus affichée ensuite. Secret : %s/%s\n", ns, secretName)
			return nil
		})
	addClusterFlag(cmd, &name)
	f := cmd.Flags()
	f.StringVar(&tenant, "tenant", "", "locataire de la clé (obligatoire)")
	f.StringSliceVar(&models, "models", nil, "modèles autorisés pour la clé (défaut : ceux du locataire)")
	f.StringVar(&expires, "expires", "", "date d'expiration AAAA-MM-JJ (incluse, UTC)")
	return cmd
}

// keyNotIssued explains why the Secret of an ApiKey did not appear: the
// Ready condition of the ApiKey when it is not True, else the missing Secret.
func keyNotIssued(ctx context.Context, c *product.Client, tenant, key string) error {
	const what = "la clé n'a pas été émise"
	ak, err := c.GetKey(ctx, tenant, key)
	if err == nil {
		if cond := meta.FindStatusCondition(ak.Status.Conditions, v1alpha1.ConditionReady); cond != nil && cond.Status != metav1.ConditionTrue {
			return fmt.Errorf("%s : %s", what, notReadyReason(ak.Status.Conditions))
		}
	}
	return fmt.Errorf("%s : Secret %s/%s absent après %s ; %s", what, product.TenantNamespace(tenant),
		product.KeySecretName(key), durationText(productTimeouts.KeySecret), operatorLogsHint)
}

func newKeyListCmd() *cobra.Command {
	var name, tenant string
	cmd := productCmd("list", "Liste les clés d'un locataire", positional(), func(cmd *cobra.Command, _ []string) error {
		if err := requireTenant(tenant); err != nil {
			return err
		}
		c, err := productClient(name)
		if err != nil {
			return err
		}
		keys, err := c.ListKeys(cmd.Context(), tenant)
		if err != nil {
			return fmt.Errorf("lecture des clés : %w", err)
		}
		out := cmd.OutOrStdout()
		if len(keys) == 0 {
			_, _ = fmt.Fprintf(out, "Aucune clé pour le locataire %s.\n", tenant)
			return nil
		}
		t := newTable(out, "NOM", "ALIAS", "MODÈLES", "EXPIRE", "PRÊT", "SECRET")
		for i := range keys {
			k := &keys[i]
			models := "(du locataire)"
			if len(k.Spec.Models) > 0 {
				models = strings.Join(k.Spec.Models, ",")
			}
			expire := "jamais"
			if k.Spec.ExpiresAt != nil {
				expire = k.Spec.ExpiresAt.UTC().Format(time.DateOnly)
			}
			secret := "-"
			if k.Status.SecretRef != nil && k.Status.SecretRef.Name != "" {
				secret = k.Namespace + "/" + k.Status.SecretRef.Name
			}
			t.row(k.Name, orDash(k.Status.KeyAlias), models, expire, readyText(k.Status.Conditions), secret)
		}
		t.flush()
		return nil
	})
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVar(&tenant, "tenant", "", "locataire des clés (obligatoire)")
	return cmd
}

func newKeyRevokeCmd() *cobra.Command {
	var name, tenant string
	cmd := productCmd("revoke <nom>", "Révoque une clé d'API", positional("nom"), func(cmd *cobra.Command, args []string) error {
		key := args[0]
		if err := requireTenant(tenant); err != nil {
			return err
		}
		c, err := productClient(name)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		ns := product.TenantNamespace(tenant)
		if err := c.DeleteKey(ctx, tenant, key); apierrors.IsNotFound(err) {
			return fmt.Errorf("clé inconnue : %s/%s", ns, key)
		} else if err != nil {
			return fmt.Errorf("révocation de la clé %s/%s : %w", ns, key, err)
		}
		obj := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: key}}
		if err := c.WaitGone(ctx, obj, productTimeouts.KeyGone); err != nil {
			return goneError(err, "la clé "+ns+"/"+key, productTimeouts.KeyGone, "jazo.ai/apikey")
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Clé %s révoquée\n", key)
		return nil
	})
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVar(&tenant, "tenant", "", "locataire de la clé (obligatoire)")
	return cmd
}
