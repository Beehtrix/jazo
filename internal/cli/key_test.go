// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
)

func TestKeyCreate_printsKeyOnce(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	out := h.ok("key", "create", "ci", "--tenant", "acme", "--models", "chat-default,qwen", "--expires", "2027-01-31")
	want := "sk-test-ci\nConservez cette clé : elle n'est plus affichée ensuite. Secret : tenant-acme/ci-apikey\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if n := strings.Count(out, "sk-test-ci"); n != 1 {
		t.Errorf("key printed %d times, want once", n)
	}
	k, err := h.c.GetKey(t.Context(), "acme", "ci")
	if err != nil {
		t.Fatal(err)
	}
	if k.Spec.Name != "ci" || !slices.Equal(k.Spec.Models, []string{"chat-default", "qwen"}) {
		t.Errorf("spec = %+v", k.Spec)
	}
	if k.Spec.ExpiresAt == nil || !k.Spec.ExpiresAt.Time.Equal(time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("expiresAt = %v, want the end of 2027-01-31 UTC", k.Spec.ExpiresAt)
	}
}

func TestKeyCreate_notIssuedShowsReadyMessage(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	h.keyRefused = true
	out, errOut := h.fails("key", "create", "ci", "--tenant", "acme", "--models", "gpt")
	if out != "" {
		t.Errorf("stdout = %q", out)
	}
	want := "Erreur : la clé n'a pas été émise : ModelNotAllowed : model \"gpt\" is not allowed for tenant acme\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func TestKeyCreate_notIssuedWithoutCondition(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	h.operator = false
	_, errOut := h.fails("key", "create", "ci", "--tenant", "acme")
	want := "Erreur : la clé n'a pas été émise : Secret tenant-acme/ci-apikey absent après 50ms ; consultez `kubectl -n jazo-product logs deploy/jazo-operator`\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func TestKeyCreate_refusals(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0),
		&v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "old"}})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"key", "create", "ci"}, "Erreur : --tenant est obligatoire\n"},
		{[]string{"key", "create", "ci", "--tenant", "nope"}, "Erreur : locataire inconnu : nope\n"},
		{[]string{"key", "create", "old", "--tenant", "acme"}, "Erreur : la clé old existe déjà dans le locataire acme\n"},
		{[]string{"key", "create", "ci", "--tenant", "acme", "--expires", "31/01/2027"}, "Erreur : date d'expiration invalide « 31/01/2027 » (format AAAA-MM-JJ)\n"},
		{[]string{"key", "create", "ci", "--tenant", "acme", "--expires", "2020-01-01"}, "Erreur : date d'expiration dans le passé : 2020-01-01\n"},
	} {
		if _, errOut := h.fails(c.args...); errOut != c.want {
			t.Errorf("jazo %s: stderr = %q, want %q", strings.Join(c.args, " "), errOut, c.want)
		}
	}
}

func TestKeyList(t *testing.T) {
	exp := metav1.NewTime(time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC))
	h := newHarness(t, tenant("acme", "Acme", 0, 0),
		&v1alpha1.ApiKey{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "admin"},
			Status: v1alpha1.ApiKeyStatus{KeyAlias: "tenant-acme/admin", SecretRef: &corev1.LocalObjectReference{Name: "admin-apikey"},
				Conditions: []metav1.Condition{readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled)}},
		},
		&v1alpha1.ApiKey{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "ci"},
			Spec:       v1alpha1.ApiKeySpec{Models: []string{"a", "b"}, ExpiresAt: &exp},
			Status:     v1alpha1.ApiKeyStatus{Conditions: []metav1.Condition{readyCond(metav1.ConditionFalse, v1alpha1.ReasonModelNotAllowed)}},
		},
		&v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-other", Name: "elsewhere"}},
	)
	row := func(a, b, c, d, e, f string) string {
		return fmt.Sprintf("%-7s%-19s%-16s%-12s%-23s%s\n", a, b, c, d, e, f)
	}
	want := row("NOM", "ALIAS", "MODÈLES", "EXPIRE", "PRÊT", "SECRET") +
		row("admin", "tenant-acme/admin", "(du locataire)", "jamais", "oui", "tenant-acme/admin-apikey") +
		row("ci", "-", "a,b", "2027-01-31", "non (ModelNotAllowed)", "-")
	if out := h.ok("key", "list", "--tenant", "acme"); out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	if out := h.ok("key", "list", "--tenant", "beta"); out != "Aucune clé pour le locataire beta.\n" {
		t.Errorf("empty: stdout = %q", out)
	}
}

func TestKeyRevoke(t *testing.T) {
	h := newHarness(t, tenant("acme", "Acme", 0, 0),
		&v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-acme", Name: "ci"}})
	if out := h.ok("key", "revoke", "ci", "--tenant", "acme"); out != "Clé ci révoquée\n" {
		t.Errorf("stdout = %q", out)
	}
	if _, err := h.c.GetKey(t.Context(), "acme", "ci"); !apierrors.IsNotFound(err) {
		t.Errorf("key must be gone: %v", err)
	}
	if _, errOut := h.fails("key", "revoke", "ci", "--tenant", "acme"); errOut != "Erreur : clé inconnue : tenant-acme/ci\n" {
		t.Errorf("unknown: stderr = %q", errOut)
	}
}
