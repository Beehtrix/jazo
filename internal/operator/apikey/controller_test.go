// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apikey_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/testutil"
)

// timeout bounds every wait of this suite.
const timeout = 20 * time.Second

const (
	ns    = "tenant-acme"
	alias = "tenant-acme/ci"
)

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Create(context.Background(), obj); err != nil {
		t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
	}
}

// startWithTenant starts an Env with the Ready tenant acme allowing models,
// whose namespace tenant-acme carries the jazo.ai/tenant label.
func startWithTenant(t *testing.T, models ...string) *testutil.Env {
	t.Helper()
	env := testutil.Start(t)
	create(t, env.Client, &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       v1alpha1.TenantSpec{AllowedModels: models},
	})
	testutil.Eventually(t, timeout, func() bool {
		var tn v1alpha1.Tenant
		if env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn) != nil {
			return false
		}
		return meta.IsStatusConditionTrue(tn.Status.Conditions, v1alpha1.ConditionReady)
	})
	return env
}

func newKey(namespace, name string, models ...string) *v1alpha1.ApiKey {
	return &v1alpha1.ApiKey{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec:       v1alpha1.ApiKeySpec{Name: name, Models: models},
	}
}

func getKey(c client.Client, namespace, name string) (*v1alpha1.ApiKey, error) {
	var ak v1alpha1.ApiKey
	err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &ak)
	return &ak, err
}

// ready returns the Ready condition of ApiKey namespace/name, nil when unset.
func ready(c client.Client, namespace, name string) *metav1.Condition {
	ak, err := getKey(c, namespace, name)
	if err != nil {
		return nil
	}
	return meta.FindStatusCondition(ak.Status.Conditions, v1alpha1.ConditionReady)
}

// waitCondition waits for the Ready condition of ApiKey namespace/name to have
// status and reason, and returns it.
func waitCondition(t *testing.T, c client.Client, namespace, name string, status metav1.ConditionStatus, reason string) metav1.Condition {
	t.Helper()
	var got metav1.Condition
	testutil.Eventually(t, timeout, func() bool {
		cond := ready(c, namespace, name)
		if cond == nil || cond.Status != status || cond.Reason != reason {
			return false
		}
		got = *cond
		return true
	})
	return got
}

func waitReady(t *testing.T, c client.Client, namespace, name string) {
	t.Helper()
	waitCondition(t, c, namespace, name, metav1.ConditionTrue, v1alpha1.ReasonReconciled)
}

func getSecret(c client.Client, namespace, name string) (*corev1.Secret, error) {
	var s corev1.Secret
	err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &s)
	return &s, err
}

// requests returns the requests of the created keys; tests print these,
// never the secrets.
func requests(env *testutil.Env) []litellm.KeyRequest {
	created := env.LiteLLM.CreatedKeys()
	out := make([]litellm.KeyRequest, len(created))
	for i, c := range created {
		out[i] = c.Request
	}
	return out
}

func setSpec(t *testing.T, c client.Client, namespace, name string, mutate func(*v1alpha1.ApiKeySpec)) {
	t.Helper()
	ak, err := getKey(c, namespace, name)
	if err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(ak.DeepCopy())
	mutate(&ak.Spec)
	if err := c.Patch(context.Background(), ak, patch); err != nil {
		t.Fatal(err)
	}
}

func count(entries []string, name string) int {
	n := 0
	for _, e := range entries {
		if e == name {
			n++
		}
	}
	return n
}

// poke changes an annotation of the ApiKey to trigger a reconcile.
func poke(t *testing.T, c client.Client, namespace, name, value string) {
	t.Helper()
	ak, err := getKey(c, namespace, name)
	if err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(ak.DeepCopy())
	if ak.Annotations == nil {
		ak.Annotations = map[string]string{}
	}
	ak.Annotations["test.jazo.ai/poke"] = value
	if err := c.Patch(context.Background(), ak, patch); err != nil {
		t.Fatal(err)
	}
}

func hasEvent(c client.Client, name, typ, reason string) bool {
	var list eventsv1.EventList
	if err := c.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		return false
	}
	for _, e := range list.Items {
		if e.Regarding.Kind == "ApiKey" && e.Regarding.Name == name && e.Type == typ && e.Reason == reason {
			return true
		}
	}
	return false
}

func TestApiKeyGeneratesSecretAndLiteLLMKey(t *testing.T) {
	env := startWithTenant(t, "m1", "m2")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")

	created := env.LiteLLM.CreatedKeys()
	if len(created) != 1 {
		t.Fatalf("CreateKey calls = %d, want 1", len(created))
	}
	req := created[0].Request
	if req.TeamID != "acme" || req.Alias != alias || !slices.Equal(req.Models, []string{"m1"}) || req.Duration != "" {
		t.Errorf("KeyRequest = %+v, want team acme, alias %s, models [m1], no duration", req, alias)
	}

	ak, err := getKey(env.Client, ns, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if ak.Status.SecretRef == nil || ak.Status.SecretRef.Name != "ci-apikey" {
		t.Errorf("status.secretRef = %+v, want ci-apikey", ak.Status.SecretRef)
	}
	if ak.Status.KeyAlias != alias {
		t.Errorf("status.keyAlias = %q, want %q", ak.Status.KeyAlias, alias)
	}
	if !slices.Contains(ak.Finalizers, "jazo.ai/apikey") {
		t.Errorf("finalizers = %v, want jazo.ai/apikey", ak.Finalizers)
	}

	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	if sec.Type != corev1.SecretTypeOpaque {
		t.Errorf("secret type = %q, want Opaque", sec.Type)
	}
	if got := string(sec.Data["api-key"]); got != created[0].Secret {
		t.Error("secret api-key differs from the key LiteLLM returned")
	}
	if sec.Labels["jazo.ai/tenant"] != "acme" || sec.Labels["jazo.ai/apikey"] != "ci" {
		t.Errorf("secret labels = %v, want jazo.ai/tenant=acme, jazo.ai/apikey=ci", sec.Labels)
	}
	refs := sec.OwnerReferences
	if len(refs) != 1 || refs[0].Kind != "ApiKey" || refs[0].Name != "ci" || refs[0].UID != ak.UID ||
		refs[0].Controller == nil || !*refs[0].Controller || refs[0].BlockOwnerDeletion != nil {
		t.Errorf("secret ownerReferences = %+v, want a controller reference to ApiKey ci without blockOwnerDeletion", refs)
	}
	testutil.Eventually(t, timeout, func() bool {
		return hasEvent(env.Client, "ci", corev1.EventTypeNormal, v1alpha1.ReasonReconciled)
	})
}

func TestApiKeyIsIdempotentWhenSecretValid(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	first := string(sec.Data["api-key"])

	infos := count(env.LiteLLM.Calls(), "KeyInfo")
	poke(t, env.Client, ns, "ci", "1")
	// The poke reconcile validates the key in the Secret with KeyInfo.
	testutil.Eventually(t, timeout, func() bool { return count(env.LiteLLM.Calls(), "KeyInfo") > infos })

	if n := count(env.LiteLLM.Calls(), "CreateKey"); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1", n)
	}
	sec, err = getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["api-key"]) != first {
		t.Error("secret api-key changed although the key is valid")
	}

	infos = count(env.LiteLLM.Calls(), "KeyInfo")
	poke(t, env.Client, ns, "ci", "2")
	testutil.Eventually(t, timeout, func() bool { return count(env.LiteLLM.Calls(), "KeyInfo") > infos })
	waitReady(t, env.Client, ns, "ci")
	if n := count(env.LiteLLM.Calls(), "CreateKey"); n != 1 {
		t.Errorf("CreateKey calls after a second poke = %d, want 1", n)
	}
}

func TestApiKeyRegeneratesWhenLiteLLMForgotIt(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	first := string(sec.Data["api-key"])

	mark := len(env.Journal.Entries())
	env.LiteLLM.ForgetKeys(alias)
	poke(t, env.Client, ns, "ci", "1")
	testutil.Eventually(t, timeout, func() bool {
		s, err := getSecret(env.Client, ns, "ci-apikey")
		return err == nil && string(s.Data["api-key"]) != first
	})

	created := env.LiteLLM.CreatedKeys()
	if len(created) != 2 {
		t.Fatalf("CreateKey calls = %d, want 2", len(created))
	}
	sec, err = getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["api-key"]) != created[1].Secret {
		t.Error("secret api-key is not the regenerated key")
	}
	after := env.Journal.Entries()[mark:]
	del := slices.Index(after, "LiteLLM.DeleteKeyByAlias")
	gen := slices.Index(after, "LiteLLM.CreateKey")
	if del < 0 || gen < 0 || del > gen {
		t.Errorf("calls after LiteLLM forgot the key = %v, want DeleteKeyByAlias before CreateKey", after)
	}
	if keys := env.LiteLLM.Keys(); len(keys) != 1 || keys[0].Alias != alias {
		t.Errorf("LiteLLM keys = %+v, want only %s", keys, alias)
	}
	waitReady(t, env.Client, ns, "ci")
}

func TestApiKeyRefusesModelsOutsideTenant(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1", "m2"))
	cond := waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonModelNotAllowed)
	if !strings.Contains(cond.Message, "m2") || strings.Contains(cond.Message, "m1") {
		t.Errorf("condition message = %q, want it to name m2 only", cond.Message)
	}
	if n := count(env.LiteLLM.Calls(), "CreateKey"); n != 0 {
		t.Errorf("CreateKey calls = %d, want 0", n)
	}
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey: err = %v, want not found", err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return hasEvent(env.Client, "ci", corev1.EventTypeWarning, v1alpha1.ReasonModelNotAllowed)
	})
}

func TestApiKeyInheritsTenantModelsWhenUnset(t *testing.T) {
	env := startWithTenant(t, "m1", "m2")
	create(t, env.Client, newKey(ns, "ci"))
	waitReady(t, env.Client, ns, "ci")
	reqs := requests(env)
	if len(reqs) != 1 || !slices.Equal(reqs[0].Models, []string{"m1", "m2"}) {
		t.Fatalf("key requests = %+v, want one key with models [m1 m2]", reqs)
	}

	// A tenant allowing no model: the key would be unrestricted, so none is created.
	create(t, env.Client, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "empty"}})
	create(t, env.Client, newKey("tenant-empty", "ci"))
	waitCondition(t, env.Client, "tenant-empty", "ci", metav1.ConditionFalse, v1alpha1.ReasonModelNotAllowed)
	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1", n)
	}
	if _, err := getSecret(env.Client, "tenant-empty", "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret tenant-empty/ci-apikey: err = %v, want not found", err)
	}
}

func TestApiKeyWithoutTenantIsNotReady(t *testing.T) {
	env := testutil.Start(t)
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "plain"}})
	create(t, env.Client, newKey("plain", "ci", "m1"))
	waitCondition(t, env.Client, "plain", "ci", metav1.ConditionFalse, v1alpha1.ReasonNoTenant)

	// The label names a tenant that does not exist.
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ghost", Labels: map[string]string{"jazo.ai/tenant": "ghost"}}})
	create(t, env.Client, newKey("ghost", "ci", "m1"))
	waitCondition(t, env.Client, "ghost", "ci", metav1.ConditionFalse, v1alpha1.ReasonNoTenant)
	if n := count(env.LiteLLM.Calls(), "CreateKey"); n != 0 {
		t.Errorf("CreateKey calls = %d, want 0", n)
	}
}

func TestApiKeyExpiryDurationAndExpiredRefusal(t *testing.T) {
	env := startWithTenant(t, "m1")
	soon := newKey(ns, "ci", "m1")
	soon.Spec.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(90 * time.Second)}
	create(t, env.Client, soon)
	waitReady(t, env.Client, ns, "ci")
	reqs := requests(env)
	if len(reqs) != 1 || reqs[0].Duration != "2m" {
		t.Fatalf("key requests = %+v, want one key with duration 2m (90 s rounded up)", reqs)
	}
	keys := env.LiteLLM.Keys()
	if want := testutil.ClockStart.Add(2 * time.Minute); len(keys) != 1 || keys[0].Expires == nil || !keys[0].Expires.Equal(want) {
		t.Errorf("LiteLLM keys = %+v, want one key expiring at %s", keys, want)
	}

	past := newKey(ns, "old", "m1")
	past.Spec.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(-time.Hour)}
	create(t, env.Client, past)
	waitCondition(t, env.Client, ns, "old", metav1.ConditionFalse, v1alpha1.ReasonExpired)
	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1", n)
	}
	if _, err := getSecret(env.Client, ns, "old-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret old-apikey: err = %v, want not found", err)
	}
}

func TestApiKeyDeleteRevokesLiteLLMKey(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")

	mark := len(env.Journal.Entries())
	if err := env.Client.Delete(context.Background(), newKey(ns, "ci")); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, err := getKey(env.Client, ns, "ci")
		return apierrors.IsNotFound(err)
	})
	if !slices.Contains(env.Journal.Entries()[mark:], "LiteLLM.DeleteKeyByAlias") {
		t.Errorf("calls after deletion = %v, want LiteLLM.DeleteKeyByAlias", env.Journal.Entries()[mark:])
	}
	if keys := env.LiteLLM.Keys(); len(keys) != 0 {
		t.Errorf("LiteLLM keys = %+v, want none", keys)
	}
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey: err = %v, want not found", err)
	}
}

// Review Focus 2: an outage of LiteLLM is reported and recovered from
// without intervention.
func TestApiKeyLiteLLMDownRetries(t *testing.T) {
	env := startWithTenant(t, "m1")
	env.LiteLLM.SetDown(true)
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable)
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey while LiteLLM is down: err = %v, want not found", err)
	}

	env.LiteLLM.SetDown(false)
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatalf("secret after recovery: %v", err)
	}
	created := env.LiteLLM.CreatedKeys()
	if len(created) != 1 || string(sec.Data["api-key"]) != created[0].Secret {
		t.Errorf("after recovery: %d keys created, secret matches the key: %v", len(created), len(created) == 1 && string(sec.Data["api-key"]) == created[0].Secret)
	}
}

func TestApiKeyKeyIssueFailureIsReported(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	first := string(sec.Data["api-key"])

	env.LiteLLM.ForgetKeys(alias)
	env.LiteLLM.FailCreateKey(true)
	poke(t, env.Client, ns, "ci", "1")
	waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonKeyIssueFailed)

	env.LiteLLM.FailCreateKey(false)
	waitReady(t, env.Client, ns, "ci")
	created := env.LiteLLM.CreatedKeys()
	sec, err = getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(sec.Data["api-key"]); len(created) != 2 || got == first || got != created[1].Secret {
		t.Errorf("after recovery: key requests = %+v; the Secret must hold the second, fresh key", requests(env))
	}
}

func TestApiKeyExpiryRevokesIssuedKey(t *testing.T) {
	env := startWithTenant(t, "m1")
	k := newKey(ns, "ci", "m1")
	k.Spec.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(time.Hour)}
	create(t, env.Client, k)
	waitReady(t, env.Client, ns, "ci")

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) {
		s.ExpiresAt = &metav1.Time{Time: testutil.ClockStart.Add(-time.Minute)}
	})
	cond := waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonExpired)
	if !strings.Contains(cond.Message, "previously issued key revoked") {
		t.Errorf("condition message = %q, want it to say the key was revoked", cond.Message)
	}
	if keys := env.LiteLLM.Keys(); len(keys) != 0 {
		t.Errorf("LiteLLM keys = %d, want none", len(keys))
	}
	if _, err := getSecret(env.Client, ns, "ci-apikey"); !apierrors.IsNotFound(err) {
		t.Errorf("secret ci-apikey: err = %v, want not found", err)
	}
	ak, err := getKey(env.Client, ns, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if ak.Status.SecretRef != nil || ak.Status.KeyAlias != "" {
		t.Errorf("status = %+v, want secretRef and keyAlias cleared", ak.Status)
	}
}

// keyModels returns the models of the LiteLLM key with alias a, and whether it exists.
func keyModels(env *testutil.Env, a string) ([]string, bool) {
	for _, k := range env.LiteLLM.Keys() {
		if k.Alias == a {
			return k.Models, true
		}
	}
	return nil, false
}

func TestApiKeyUpdatesModelsInPlaceWhenSpecChanges(t *testing.T) {
	env := startWithTenant(t, "m1", "m2")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	first := string(sec.Data["api-key"])

	setSpec(t, env.Client, ns, "ci", func(s *v1alpha1.ApiKeySpec) { s.Models = []string{"m2"} })
	testutil.Eventually(t, timeout, func() bool {
		m, ok := keyModels(env, alias)
		return ok && slices.Equal(m, []string{"m2"})
	})
	waitReady(t, env.Client, ns, "ci")

	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1 (the models are updated in place)", n)
	}
	if n := count(env.LiteLLM.Calls(), "DeleteKeyByAlias"); n != 1 {
		// The single DeleteKeyByAlias is the stale-alias sweep of the first issue.
		t.Errorf("DeleteKeyByAlias calls = %d, want 1", n)
	}
	sec, err = getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["api-key"]) != first {
		t.Error("secret api-key changed although only the models changed")
	}
	if keys := env.LiteLLM.Keys(); len(keys) != 1 {
		t.Errorf("LiteLLM keys = %d, want 1", len(keys))
	}
}

func TestApiKeyFollowsTenantModelsWithoutRotation(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci"))
	waitReady(t, env.Client, ns, "ci")
	sec, err := getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	first := string(sec.Data["api-key"])

	var tn v1alpha1.Tenant
	if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(tn.DeepCopy())
	tn.Spec.AllowedModels = []string{"m1", "m2"}
	if err := env.Client.Patch(context.Background(), &tn, patch); err != nil {
		t.Fatal(err)
	}
	// No poke of the ApiKey: the Tenant watch alone must bring the new models.
	testutil.Eventually(t, timeout, func() bool {
		m, ok := keyModels(env, alias)
		return ok && slices.Equal(m, []string{"m1", "m2"})
	})
	if n := len(env.LiteLLM.CreatedKeys()); n != 1 {
		t.Errorf("CreateKey calls = %d, want 1 (no rotation)", n)
	}
	sec, err = getSecret(env.Client, ns, "ci-apikey")
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["api-key"]) != first {
		t.Error("secret api-key changed when the tenant allowed models changed")
	}
	waitReady(t, env.Client, ns, "ci")
}

func TestApiKeyDeleteDuringOutageKeepsFinalizer(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci", "m1"))
	waitReady(t, env.Client, ns, "ci")

	env.LiteLLM.SetDown(true)
	if err := env.Client.Delete(context.Background(), newKey(ns, "ci")); err != nil {
		t.Fatal(err)
	}
	waitCondition(t, env.Client, ns, "ci", metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable)
	ak, err := getKey(env.Client, ns, "ci")
	if err != nil || ak.DeletionTimestamp == nil || !slices.Contains(ak.Finalizers, "jazo.ai/apikey") {
		t.Fatalf("ApiKey during the outage: err = %v; want it terminating with its finalizer", err)
	}

	env.LiteLLM.SetDown(false)
	testutil.Eventually(t, timeout, func() bool {
		_, err := getKey(env.Client, ns, "ci")
		return apierrors.IsNotFound(err)
	})
	if keys := env.LiteLLM.Keys(); len(keys) != 0 {
		t.Errorf("LiteLLM keys = %d, want none", len(keys))
	}
}

// Only a spec change of the Tenant (generation) reaches its keys: status
// writes (quota usage every minute) and metadata changes must not fan out
// KeyInfo calls to every key of the tenant.
func TestApiKeyIgnoresTenantChangesWithoutNewGeneration(t *testing.T) {
	env := startWithTenant(t, "m1")
	create(t, env.Client, newKey(ns, "ci"))
	waitReady(t, env.Client, ns, "ci")
	time.Sleep(time.Second) // let the reconciles of the creation settle
	infos := count(env.LiteLLM.Calls(), "KeyInfo")

	var tn v1alpha1.Tenant
	if err := env.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &tn); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(tn.DeepCopy())
	tn.Annotations = map[string]string{"test.jazo.ai/poke": "1"}
	if err := env.Client.Patch(context.Background(), &tn, patch); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if n := count(env.LiteLLM.Calls(), "KeyInfo"); n != infos {
		t.Errorf("KeyInfo calls after a metadata-only Tenant change = %d, want %d", n, infos)
	}
}
