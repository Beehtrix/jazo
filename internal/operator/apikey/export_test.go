// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apikey_test

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/testutil"
)

const chatNS = "jazo-chat"

func createNamespace(t *testing.T, env *testutil.Env, name string) {
	t.Helper()
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
}

func exportedKey(name string, targets ...v1alpha1.SecretExport) *v1alpha1.ApiKey {
	k := newKey(ns, name, "m1")
	k.Spec.ExportTo = targets
	return k
}

func to(namespace, name string) v1alpha1.SecretExport {
	return v1alpha1.SecretExport{Namespace: namespace, Name: name}
}

// primaryValue returns the key held by the ApiKey Secret <name>-apikey.
func primaryValue(t *testing.T, env *testutil.Env, name string) string {
	t.Helper()
	sec, err := getSecret(env.Client, ns, name+"-apikey")
	if err != nil {
		t.Fatalf("secret %s-apikey: %v", name, err)
	}
	return string(sec.Data["api-key"])
}

// waitCopy waits for the Secret namespace/name to hold want.
func waitCopy(t *testing.T, env *testutil.Env, namespace, name, want string) *corev1.Secret {
	t.Helper()
	var got *corev1.Secret
	testutil.Eventually(t, timeout, func() bool {
		s, err := getSecret(env.Client, namespace, name)
		if err != nil || string(s.Data["api-key"]) != want {
			return false
		}
		got = s
		return true
	})
	return got
}

func waitGone(t *testing.T, env *testutil.Env, namespace, name string) {
	t.Helper()
	testutil.Eventually(t, timeout, func() bool {
		_, err := getSecret(env.Client, namespace, name)
		return apierrors.IsNotFound(err)
	})
}

func TestApiKeyExportCreatesEqualCopy(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	waitReady(t, env.Client, ns, "ci")

	value := primaryValue(t, env, "ci")
	if value == "" {
		t.Fatal("the ApiKey Secret holds no key")
	}
	cp := waitCopy(t, env, chatNS, "acme-key", value)
	if len(cp.Data) != 1 || cp.Type != corev1.SecretTypeOpaque {
		t.Errorf("copy: type %q, data keys %d; want Opaque with api-key only", cp.Type, len(cp.Data))
	}
	if cp.Labels["jazo.ai/apikey"] != "tenant-acme.ci" || cp.Labels["jazo.ai/exported-from"] != ns {
		t.Errorf("copy labels = %v, want jazo.ai/apikey=tenant-acme.ci, jazo.ai/exported-from=%s", cp.Labels, ns)
	}
	if cp.Annotations["jazo.ai/source"] != "tenant-acme/ci-apikey" {
		t.Errorf("copy annotations = %v, want jazo.ai/source=tenant-acme/ci-apikey", cp.Annotations)
	}
	if len(cp.OwnerReferences) != 0 {
		t.Errorf("copy ownerReferences = %+v, want none (cross-namespace)", cp.OwnerReferences)
	}
	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1", n)
	}
	if cond := ready(env.Client, ns, "ci"); cond == nil || !strings.Contains(cond.Message, chatNS+"/acme-key") {
		t.Errorf("Ready condition = %+v, want its message to name the copy", cond)
	}
}

func TestApiKeyExportFollowsReissue(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	waitReady(t, env.Client, ns, "ci")
	first := primaryValue(t, env, "ci")
	waitCopy(t, env, chatNS, "acme-key", first)

	env.LiteLLM.ForgetKeys(alias)
	poke(t, env.Client, ns, "ci", "1")
	testutil.Eventually(t, timeout, func() bool { return len(env.LiteLLM.CreatedKeys()) == 2 })
	second := env.LiteLLM.CreatedKeys()[1].Secret
	waitCopy(t, env, chatNS, "acme-key", second)
	if primaryValue(t, env, "ci") != second {
		t.Error("the ApiKey Secret does not hold the reissued key")
	}
}

func TestApiKeyExportRemovedEntryDeletesCopy(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	createNamespace(t, env, "other")
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key"), to("other", "k")))
	waitReady(t, env.Client, ns, "ci")
	value := primaryValue(t, env, "ci")
	waitCopy(t, env, chatNS, "acme-key", value)
	waitCopy(t, env, "other", "k", value)

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) { s.ExportTo = []v1alpha1.SecretExport{to(chatNS, "acme-key")} })
	waitGone(t, env, "other", "k")
	waitCopy(t, env, chatNS, "acme-key", value)

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) { s.ExportTo = nil })
	waitGone(t, env, chatNS, "acme-key")
	if primaryValue(t, env, "ci") != value {
		t.Error("the ApiKey Secret changed when exports were removed")
	}
	waitReady(t, env.Client, ns, "ci")
}

func TestApiKeyExportConflictOnForeignSecret(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: chatNS, Name: "foreign"},
		Data:       map[string][]byte{"api-key": []byte("not-ours")},
	})
	create(t, env.Client, exportedKey("ci", to(chatNS, "foreign"), to(chatNS, "acme-key")))
	cond := waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonExportConflict)
	if !strings.Contains(cond.Message, chatNS+"/foreign") || strings.Contains(cond.Message, "acme-key") {
		t.Errorf("condition message = %q, want it to name %s/foreign only", cond.Message, chatNS)
	}
	value := primaryValue(t, env, "ci")
	if strings.Contains(cond.Message, value) {
		t.Error("the condition message carries the key value")
	}
	foreign, err := getSecret(env.Client, chatNS, "foreign")
	if err != nil {
		t.Fatal(err)
	}
	if string(foreign.Data["api-key"]) != "not-ours" || foreign.Labels["jazo.ai/exported-from"] != "" {
		t.Error("the foreign Secret was modified")
	}
	// The key stays issued and the other target is exported.
	waitCopy(t, env, chatNS, "acme-key", value)
	ak, err := getKey(env.Client, ns, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if ak.Status.SecretRef == nil || ak.Status.KeyAlias != alias {
		t.Errorf("status = %+v, want secretRef and keyAlias set", ak.Status)
	}
	testutil.Eventually(t, timeout, func() bool {
		return hasEvent(env.Client, "ci", corev1.EventTypeWarning, v1alpha1.ReasonExportConflict)
	})

	// Once the foreign Secret is gone, the copy takes its place.
	if err := env.Client.Delete(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	waitCopy(t, env, chatNS, "foreign", value)
	waitReady(t, env.Client, ns, "ci")

}

func TestApiKeyExportRejectsInvalidTargets(t *testing.T) {
	env := startWithTenant(t, "m1")
	for name, targets := range map[string][]v1alpha1.SecretExport{
		"dup":     {to(chatNS, "a"), to(chatNS, "a")},
		"badns":   {to("Jazo_Chat", "a")},
		"badname": {to(chatNS, "A_B")},
		// -apikey is reserved: neither its own Secret nor another tenant's future one.
		"self":    {to(ns, "self-apikey")},
		"squat":   {to("tenant-other", "ci-apikey")},
		"toomany": {to("a", "a"), to("b", "a"), to("c", "a"), to("d", "a"), to("e", "a")},
	} {
		err := env.Client.Create(context.Background(), exportedKey(name, targets...))
		if !apierrors.IsInvalid(err) {
			t.Errorf("ApiKey %s with exportTo %v: err = %v, want invalid", name, targets, err)
		}
	}
	if err := env.Client.Create(context.Background(), exportedKey("ok", to(chatNS, "a.b-c"), to(chatNS, "a"))); err != nil {
		t.Errorf("ApiKey with valid exportTo: %v", err)
	}
}

func TestApiKeyExportWaitsForNamespace(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	cond := waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonExportNamespaceMissing)
	if !strings.Contains(cond.Message, chatNS) {
		t.Errorf("condition message = %q, want it to name %s", cond.Message, chatNS)
	}
	var nsObj corev1.Namespace
	if err := env.Client.Get(context.Background(), clientKey("", chatNS), &nsObj); !apierrors.IsNotFound(err) {
		t.Errorf("namespace %s: err = %v, want not found (never created by the operator)", chatNS, err)
	}
	value := primaryValue(t, env, "ci")

	createNamespace(t, env, chatNS)
	waitCopy(t, env, chatNS, "acme-key", value)
	waitReady(t, env.Client, ns, "ci")
}

func TestApiKeyExportDeletedByFinalizer(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	waitReady(t, env.Client, ns, "ci")
	waitCopy(t, env, chatNS, "acme-key", primaryValue(t, env, "ci"))

	if err := env.Client.Delete(context.Background(), newKey(ns, "ci")); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, err := getKey(env.Client, ns, "ci")
		return apierrors.IsNotFound(err)
	})
	if _, err := getSecret(env.Client, chatNS, "acme-key"); !apierrors.IsNotFound(err) {
		t.Errorf("copy after deletion: err = %v, want not found", err)
	}
}

func TestApiKeyExportDeletedOnExpiry(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	k := exportedKey("ci", to(chatNS, "acme-key"))
	k.Spec.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(time.Hour)}
	create(t, env.Client, k)
	waitReady(t, env.Client, ns, "ci")
	waitCopy(t, env, chatNS, "acme-key", primaryValue(t, env, "ci"))

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) {
		s.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(-time.Minute)}
	})
	waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonExpired)
	waitGone(t, env, chatNS, "acme-key")
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey: err = %v, want not found", err)
	}
	// The refusal is stable: the copy does not come back.
	poke(t, env.Client, ns, "ci", "1")
	time.Sleep(time.Second)
	if _, err := getSecret(env.Client, chatNS, "acme-key"); !apierrors.IsNotFound(err) {
		t.Errorf("copy after a reconcile of the expired key: err = %v, want not found", err)
	}
}

func TestApiKeyExportDeletedCopyIsRecreated(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	waitReady(t, env.Client, ns, "ci")
	value := primaryValue(t, env, "ci")
	cp := waitCopy(t, env, chatNS, "acme-key", value)

	if err := env.Client.Delete(context.Background(), cp); err != nil {
		t.Fatal(err)
	}
	// No poke: the watch on copies alone must restore it.
	testutil.Eventually(t, timeout, func() bool {
		s, err := getSecret(env.Client, chatNS, "acme-key")
		return err == nil && s.UID != cp.UID && string(s.Data["api-key"]) == value
	})

	// A copy edited by hand is put back as well.
	cp, err := getSecret(env.Client, chatNS, "acme-key")
	if err != nil {
		t.Fatal(err)
	}
	cp.Data["api-key"] = []byte("tampered")
	if err := env.Client.Update(context.Background(), cp); err != nil {
		t.Fatal(err)
	}
	waitCopy(t, env, chatNS, "acme-key", value)
	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1", n)
	}
}

func clientKey(namespace, name string) client.ObjectKey {
	return client.ObjectKey{Namespace: namespace, Name: name}
}

func TestApiKeyExportDeletedOnModelNotAllowed(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	create(t, env.Client, exportedKey("ci", to(chatNS, "acme-key")))
	waitReady(t, env.Client, ns, "ci")
	waitCopy(t, env, chatNS, "acme-key", primaryValue(t, env, "ci"))

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) { s.Models = []string{"m2"} })
	waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonModelNotAllowed)
	waitGone(t, env, chatNS, "acme-key")
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey: err = %v, want not found", err)
	}
}

// <namespace>.<name> is the label value of the copies: past 63 characters
// the ApiKey cannot be exported, but its key is still issued.
func TestApiKeyExportFailsWhenLabelTooLong(t *testing.T) {
	env := startWithTenant(t, "m1")
	createNamespace(t, env, chatNS)
	name := strings.Repeat("k", 63-len(ns)) // len(ns) + 1 + len(name) = 64
	create(t, env.Client, exportedKey(name, to(chatNS, "acme-key")))
	cond := waitCondition(t, env.Client, ns, name, metav1.ConditionFalse, v1alpha1.ReasonExportFailed)
	if !strings.Contains(cond.Message, "longer than 63 characters") {
		t.Errorf("condition message = %q, want it to explain the label limit", cond.Message)
	}
	if primaryValue(t, env, name) == "" {
		t.Error("the ApiKey Secret holds no key")
	}
	if _, err := getSecret(env.Client, chatNS, "acme-key"); !apierrors.IsNotFound(err) {
		t.Errorf("copy: err = %v, want not found", err)
	}
}
