// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

func TestTenantCreate_appliesAndWaitsReady(t *testing.T) {
	h := newHarness(t)
	out := h.ok("tenant", "create", "acme", "--display-name", "Acme SA", "--token-quota", "1000000",
		"--gpu-quota", "1", "--models", "chat-default,qwen", "--oidc-group", "acme-users", "--oidc-group", "acme-admins")
	if out != "Locataire acme créé (espace de noms tenant-acme)\n" {
		t.Errorf("stdout = %q", out)
	}
	tn, err := h.c.GetTenant(t.Context(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	s := tn.Spec
	if s.DisplayName != "Acme SA" || s.TokenQuotaPerMonth != 1000000 || s.GPUQuota.String() != "1" ||
		!slices.Equal(s.AllowedModels, []string{"chat-default", "qwen"}) || !slices.Equal(s.OIDCGroups, []string{"acme-users", "acme-admins"}) {
		t.Errorf("spec = %+v", s)
	}
}

func TestTenantCreate_notReady(t *testing.T) {
	h := newHarness(t)
	h.tenantNotReady = true
	_, errOut := h.fails("tenant", "create", "acme")
	if errOut != "Erreur : le locataire n'est pas prêt après 50ms : KeycloakUnavailable : keycloak is down ; "+operatorLogsHint+"\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestTenantCreate_noConditionYet(t *testing.T) {
	h := newHarness(t)
	h.operator = false
	_, errOut := h.fails("tenant", "create", "acme")
	if errOut != "Erreur : le locataire n'est pas prêt après 50ms : condition Ready absente ; "+operatorLogsHint+"\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestTenantCreate_refusesExistingAndInvalid(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	if _, errOut := h.fails("tenant", "create", "acme"); errOut != "Erreur : le locataire acme existe déjà\n" {
		t.Errorf("existing: stderr = %q", errOut)
	}
	if _, errOut := h.fails("tenant", "create", "Bad_Name"); !strings.HasPrefix(errOut, "Erreur : nom de locataire invalide « Bad_Name » : ") {
		t.Errorf("invalid name: stderr = %q", errOut)
	}
	if _, errOut := h.fails("tenant", "create", strings.Repeat("a", 57)); !strings.HasPrefix(errOut, "Erreur : nom de locataire invalide « ") || !strings.Contains(errOut, "56 caractères au plus") {
		t.Errorf("57 characters: stderr = %q", errOut)
	}
	if _, errOut := h.fails("tenant", "create", "platform-admins"); errOut != "Erreur : le nom de locataire « platform-admins » est réservé aux administrateurs de la plateforme\n" {
		t.Errorf("reserved name: stderr = %q", errOut)
	}
	if _, errOut := h.fails("tenant", "create", "x", "--gpu-quota", "beaucoup"); !strings.HasPrefix(errOut, "Erreur : quota GPU invalide « beaucoup » : ") {
		t.Errorf("invalid quota: stderr = %q", errOut)
	}
}

func TestTenantList(t *testing.T) {
	blocked := metav1.Condition{Type: v1alpha1.ConditionQuotaExceeded, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonQuotaExceeded, LastTransitionTime: metav1.Now()}
	h := newHarness(t,
		tenant("default", "Locataire par défaut", 0, 10, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled)),
		tenant("acme", "Acme SA", 1000, 1000, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled), blocked),
		tenant("beta", "", 0, 0, readyCond(metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable)),
	)
	row := func(a, b, c, d, e, f string) string {
		return strings.TrimRight(fmt.Sprintf("%-9s%-22s%-26s%-19s%-15s%s", a, b, c, d, e, f), " ") + "\n"
	}
	want := row("NOM", "AFFICHAGE", "PRÊT", "QUOTA JETONS/MOIS", "USAGE DU MOIS", "BLOQUÉ") +
		row("acme", "Acme SA", "oui", "1000", "1000", "oui (quota atteint)") +
		row("beta", "-", "non (LiteLLMUnavailable)", "illimité", "0", "non") +
		row("default", "Locataire par défaut", "oui", "illimité", "10", "non")
	if out := h.ok("tenant", "list"); out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
}

// A tenant asking for prompt storage gets a note under the table: the
// PromptStorage condition set by the operator.
func TestTenantList_promptStorageNote(t *testing.T) {
	const msg = "L'enregistrement des prompts n'est pas disponible dans cette version : seules les métadonnées des appels sont journalisées."
	h := newHarness(t,
		tenant("acme", "Acme SA", 0, 5, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled),
			metav1.Condition{Type: v1alpha1.ConditionPromptStorage, Status: metav1.ConditionFalse,
				Reason: v1alpha1.ReasonNotImplemented, Message: msg, LastTransitionTime: metav1.Now()}),
		tenant("beta", "", 0, 0, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled)),
	)
	row := func(a, b, c, d, e, f string) string {
		return strings.TrimRight(fmt.Sprintf("%-6s%-11s%-6s%-19s%-15s%s", a, b, c, d, e, f), " ") + "\n"
	}
	want := row("NOM", "AFFICHAGE", "PRÊT", "QUOTA JETONS/MOIS", "USAGE DU MOIS", "BLOQUÉ") +
		row("acme", "Acme SA", "oui", "illimité", "5", "non") +
		row("beta", "-", "oui", "illimité", "0", "non") +
		"\nNote (locataire acme) : " + msg + "\n"
	if out := h.ok("tenant", "list"); out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
}

func TestTenantList_empty(t *testing.T) {
	h := newHarness(t)
	if out := h.ok("tenant", "list"); out != "Aucun locataire.\n" {
		t.Errorf("stdout = %q", out)
	}
}

const deletePrompt = "Supprimer le locataire acme et toutes ses clés et modèles ? (o/N) "

func TestTenantDelete_confirmationRefused(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	out, errOut, err := h.run("n\n", "tenant", "delete", "acme")
	if err != nil || errOut != "" {
		t.Fatalf("err = %v, stderr = %q", err, errOut)
	}
	if out != deletePrompt+"Suppression annulée.\n" {
		t.Errorf("stdout = %q", out)
	}
	if _, err := h.c.GetTenant(t.Context(), "acme"); err != nil {
		t.Errorf("tenant must still exist: %v", err)
	}
}

func TestTenantDelete_confirmed(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	out, errOut, err := h.run("o\n", "tenant", "delete", "acme")
	if err != nil || errOut != "" {
		t.Fatalf("err = %v, stderr = %q", err, errOut)
	}
	if out != deletePrompt+"Locataire acme supprimé\n" {
		t.Errorf("stdout = %q", out)
	}
	if _, err := h.c.GetTenant(t.Context(), "acme"); !apierrors.IsNotFound(err) {
		t.Errorf("tenant must be gone: %v", err)
	}
}

func TestTenantDelete_yesSkipsPrompt(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	if out := h.ok("tenant", "delete", "acme", "--yes"); out != "Locataire acme supprimé\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestTenantDelete_defaultNeedsForce(t *testing.T) {
	h := newHarness(t, tenant("default", "Locataire par défaut", 0, 0))
	_, errOut := h.fails("tenant", "delete", "default", "--yes")
	if errOut != "Erreur : le locataire default porte la clé d'administration de la plateforme ; ajoutez --force pour le supprimer\n" {
		t.Errorf("stderr = %q", errOut)
	}
	if out := h.ok("tenant", "delete", "default", "--yes", "--force"); out != "Locataire default supprimé\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestTenantDelete_chatNeedsForce(t *testing.T) {
	h := newHarness(t, tenant("chat", "Interface de chat", 0, 0))
	_, errOut := h.fails("tenant", "delete", "chat", "--yes")
	if !strings.HasPrefix(errOut, "Erreur : le locataire chat porte la clé de l'interface de chat : le supprimer coupe l'accès aux modèles") ||
		!strings.HasSuffix(errOut, "ajoutez --force pour le supprimer\n") {
		t.Errorf("stderr = %q", errOut)
	}
	if out := h.ok("tenant", "delete", "chat", "--yes", "--force"); out != "Locataire chat supprimé\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestTenantDelete_unknown(t *testing.T) {
	h := newHarness(t)
	if _, errOut := h.fails("tenant", "delete", "nope", "--yes"); errOut != "Erreur : locataire inconnu : nope\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestTenantList_productCRDsAbsent(t *testing.T) {
	newHarness(t)
	prev := newProductClient
	newProductClient = func(string) (*product.Client, error) {
		return nil, &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "jazo.ai", Kind: "Tenant"}, SearchedVersions: []string{"v1alpha1"}}
	}
	t.Cleanup(func() { newProductClient = prev })
	h := &harness{t: t}
	_, errOut := h.fails("tenant", "list")
	if errOut != "Erreur : les ressources jazo.ai/v1alpha1 sont absentes du cluster : relancez « jazo install » avec cette version de jazo\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestTenantDelete_nonInteractiveNeedsYes(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	out, errOut, err := h.run("", "tenant", "delete", "acme")
	if err == nil || errOut != "Erreur : confirmation impossible : ajoutez --yes\n" {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
	if out != deletePrompt+"\n" {
		t.Errorf("stdout = %q", out)
	}
	if _, err := h.c.GetTenant(t.Context(), "acme"); err != nil {
		t.Errorf("tenant must still exist: %v", err)
	}
}

func TestTenantList_clusterFlag(t *testing.T) {
	h := newHarness(t)
	h.ok("tenant", "list")
	if h.kubeconfig != "/nonexistent/kubeconfig" {
		t.Errorf("default cluster: kubeconfig = %q, want the one of cluster jazo", h.kubeconfig)
	}
	h.ok("tenant", "list", "--cluster", "prod")
	if h.kubeconfig != "/prod/kubeconfig" {
		t.Errorf("--cluster prod: kubeconfig = %q, want the one of cluster prod", h.kubeconfig)
	}
	if _, errOut := h.fails("tenant", "list", "--cluster", "absent"); !strings.HasPrefix(errOut, "Erreur : aucune installation « absent » trouvée") {
		t.Errorf("unknown cluster: stderr = %q", errOut)
	}
}

func TestUsageErrors_areReportedInFrench(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"key", "create"}, "Erreur : argument manquant : <nom>\nVoir « jazo key create --help ».\n"},
		{[]string{"tenant", "list", "extra"}, "Erreur : argument inattendu : extra\nVoir « jazo tenant list --help ».\n"},
		{[]string{"model", "deploy", "x", "--bogus"}, "Erreur : option inconnue : --bogus\nVoir « jazo model deploy --help ».\n"},
		{[]string{"key", "list", "--tenant"}, "Erreur : valeur manquante pour l'option --tenant\nVoir « jazo key list --help ».\n"},
		{[]string{"model", "deploy", "x", "--min", "deux"}, "Erreur : valeur invalide pour l'option --min : « deux »\nVoir « jazo model deploy --help ».\n"},
		{[]string{"tenant", "delete", "acme", "-z"}, "Erreur : option inconnue : -z\nVoir « jazo tenant delete --help ».\n"},
	} {
		out, errOut, err := h.run("", c.args...)
		if err == nil || out != "" || errOut != c.want {
			t.Errorf("jazo %s: err = %v, stdout = %q, stderr = %q, want %q", strings.Join(c.args, " "), err, out, errOut, c.want)
		}
	}
	if h.built != 0 {
		t.Errorf("usage errors must not reach the cluster (%d clients built)", h.built)
	}
}
