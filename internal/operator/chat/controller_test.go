// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package chat_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/apikey"
	"jazo.ai/platform/internal/operator/chat"
	"jazo.ai/platform/internal/operator/testutil"
)

// timeout bounds every wait of this suite.
const timeout = 20 * time.Second

var ctx = context.Background()

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Create(ctx, obj); err != nil {
		t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
	}
}

func namespace(t *testing.T, env *testutil.Env, name string) {
	t.Helper()
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
}

func chatTenant(name string, models ...string) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.TenantSpec{
			AllowedModels: models,
			Chat:          &v1alpha1.TenantChat{Enabled: true},
		},
	}
}

// embedDeployment is the shared embedding ModelDeployment of platform-core
// (catalogue entry bge-m3, task embed, alias embed-default).
func embedDeployment(t *testing.T, env *testutil.Env) {
	t.Helper()
	namespace(t, env, "jazo-models")
	create(t, env.Client, &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "jazo-models", Name: "embed-default"},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: "bge-m3", Aliases: []string{"embed-default"}},
	})
}

func connections(c client.Client) (*corev1.Secret, error) {
	var s corev1.Secret
	err := c.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chat.ConnectionsSecret}, &s)
	return &s, err
}

// config is the decoded OPENAI_API_CONFIGS entry "0".
type config struct {
	Enable   bool              `json:"enable"`
	PrefixID string            `json:"prefix_id"`
	ModelIDs []string          `json:"model_ids"`
	Headers  map[string]string `json:"headers"`
}

func configOf(t *testing.T, s *corev1.Secret) config {
	t.Helper()
	var m map[string]config
	if err := json.Unmarshal(s.Data[chat.EnvConfigs], &m); err != nil {
		t.Fatalf("OPENAI_API_CONFIGS %q: %v", s.Data[chat.EnvConfigs], err)
	}
	if len(m) != 1 {
		t.Fatalf("OPENAI_API_CONFIGS has %d connections, want 1", len(m))
	}
	return m["0"]
}

// waitConnection waits for the connection Secret to satisfy cond.
func waitConnection(t *testing.T, env *testutil.Env, cond func(*corev1.Secret, config) bool) *corev1.Secret {
	t.Helper()
	var got *corev1.Secret
	testutil.Eventually(t, timeout, func() bool {
		s, err := connections(env.Client)
		if err != nil {
			return false
		}
		var m map[string]config
		if json.Unmarshal(s.Data[chat.EnvConfigs], &m) != nil {
			return false
		}
		if cond(s, m["0"]) {
			got = s
			return true
		}
		return false
	})
	return got
}

// copyValue returns the key of the copy of the ApiKey chat of tenant, "" if none.
func copyValue(c client.Client, tenant string) string {
	var s corev1.Secret
	if c.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chat.CopyName(tenant)}, &s) != nil {
		return ""
	}
	return string(s.Data[apikey.SecretKey])
}

func events(t *testing.T, c client.Client) []eventsv1.Event {
	t.Helper()
	var list eventsv1.EventList
	if err := c.List(ctx, &list); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func hasTenantEvent(t *testing.T, c client.Client, tenant, typ, reason string) bool {
	for _, e := range events(t, c) {
		if e.Regarding.Kind == "Tenant" && e.Regarding.Name == tenant && e.Type == typ && e.Reason == reason {
			return true
		}
	}
	return false
}

func TestChatConnectionDisabledWithoutChatTenant(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	s := waitConnection(t, env, func(*corev1.Secret, config) bool { return true })
	if got := string(s.Data[chat.EnvBaseURLs]); got != chat.DefaultLiteLLMURL {
		t.Errorf("OPENAI_API_BASE_URLS %q, want %s", got, chat.DefaultLiteLLMURL)
	}
	if len(s.Data[chat.EnvKeys]) != 0 || len(s.Data[chat.EnvRAGKey]) != 0 {
		t.Error("a key is published without a chat tenant")
	}
	if c := configOf(t, s); c.Enable || len(c.ModelIDs) != 0 {
		t.Errorf("connection %+v, want disabled", c)
	}
}

func TestChatConnectionUsesTheKeyOfTheChatTenant(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	embedDeployment(t, env)
	create(t, env.Client, chatTenant("chat", "qwen", "chat-default", "bge-m3", "embed-default"))

	s := waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable })
	key := copyValue(env.Client, "chat")
	if key == "" || string(s.Data[chat.EnvKeys]) != key || string(s.Data[chat.EnvRAGKey]) != key {
		t.Fatal("OPENAI_API_KEYS and RAG_OPENAI_API_KEY must hold the exported key of tenant-chat/chat")
	}
	c := configOf(t, s)
	if c.PrefixID != "chat" {
		t.Errorf("prefix_id %q, want the tenant name chat", c.PrefixID)
	}
	if want := []string{"chat-default", "qwen"}; !slices.Equal(c.ModelIDs, want) {
		t.Errorf("model_ids %v, want %v (embedding models hidden)", c.ModelIDs, want)
	}
	if h := c.Headers[chat.CustomerHeader]; h != "{{USER_EMAIL}}" {
		t.Errorf("header %s %q, want {{USER_EMAIL}}", chat.CustomerHeader, h)
	}

	var ak v1alpha1.ApiKey
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-chat", Name: chat.KeyName}, &ak); err != nil {
		t.Fatal(err)
	}
	want := []v1alpha1.SecretExport{{Namespace: chat.Namespace, Name: "chat-chat-key"}}
	if !slices.Equal(ak.Spec.ExportTo, want) || len(ak.Spec.Models) != 0 {
		t.Errorf("ApiKey chat: exportTo %v models %v, want %v and the tenant models", ak.Spec.ExportTo, ak.Spec.Models, want)
	}
	if ak.Labels[chat.LabelChat] != "true" {
		t.Errorf("ApiKey chat: labels %v lack %s", ak.Labels, chat.LabelChat)
	}
	testutil.Eventually(t, timeout, func() bool {
		return hasTenantEvent(t, env.Client, "chat", corev1.EventTypeNormal, v1alpha1.ReasonChatConnectionUpdated)
	})
	for _, e := range events(t, env.Client) {
		if strings.Contains(e.Note, key) {
			t.Errorf("event %s/%s carries the key", e.Reason, e.Regarding.Name)
		}
	}
}

func TestChatConnectionFollowsTenantModels(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, chatTenant("chat", "qwen"))
	waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return slices.Equal(c.ModelIDs, []string{"qwen"}) })

	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "chat"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.AllowedModels = []string{"qwen", "mistral"}
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	waitConnection(t, env, func(_ *corev1.Secret, c config) bool {
		return slices.Equal(c.ModelIDs, []string{"mistral", "qwen"})
	})
}

// openWebUI creates a minimal Open WebUI Deployment (rendered by Helm in a cluster).
func openWebUI(t *testing.T, env *testutil.Env) {
	t.Helper()
	labels := map[string]string{"app": "open-webui"}
	create(t, env.Client, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: chat.Namespace, Name: chat.Deployment},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "open-webui", Image: "open-webui"}}},
			},
		},
	})
}

func deployment(t *testing.T, c client.Client) *appsv1.Deployment {
	t.Helper()
	var d appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chat.Deployment}, &d); err != nil {
		t.Fatal(err)
	}
	return &d
}

// waitStamped waits for the pod template of Open WebUI to carry the hash of
// the current connection Secret, and returns it.
func waitStamped(t *testing.T, env *testutil.Env, cond func(*corev1.Secret) bool) string {
	t.Helper()
	var hash string
	testutil.Eventually(t, timeout, func() bool {
		s, err := connections(env.Client)
		if err != nil || !cond(s) {
			return false
		}
		hash = chat.Hash(s.Data)
		return deployment(t, env.Client).Spec.Template.Annotations[chat.HashAnnotation] == hash
	})
	return hash
}

func TestChatConnectionRollsOpenWebUIOnChange(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	openWebUI(t, env)
	disabled := waitStamped(t, env, func(*corev1.Secret) bool { return true })

	create(t, env.Client, chatTenant("chat", "qwen"))
	enabled := waitStamped(t, env, func(s *corev1.Secret) bool { return len(s.Data[chat.EnvKeys]) > 0 })
	if enabled == disabled {
		t.Fatal("the hash did not change with the connection")
	}
	if strings.Contains(enabled, string(mustSecret(t, env).Data[chat.EnvKeys])) {
		t.Fatal("the annotation carries the key")
	}

	// No loop: once stamped, the Deployment is left alone.
	gen := deployment(t, env.Client).Generation
	time.Sleep(2 * time.Second)
	if d := deployment(t, env.Client); d.Generation != gen || d.Spec.Template.Annotations[chat.HashAnnotation] != enabled {
		t.Errorf("Deployment generation %d -> %d: patched again without a change", gen, d.Generation)
	}

	// A Deployment recreated by Helm gets the hash back.
	if err := env.Client.Delete(ctx, deployment(t, env.Client)); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		var d appsv1.Deployment
		return apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chat.Deployment}, &d))
	})
	openWebUI(t, env)
	if got := waitStamped(t, env, func(*corev1.Secret) bool { return true }); got != enabled {
		t.Errorf("hash %s after recreation, want %s", got, enabled)
	}
}

func mustSecret(t *testing.T, env *testutil.Env) *corev1.Secret {
	t.Helper()
	s, err := connections(env.Client)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestChatConnectionRestoresAnEditedSecret(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, chatTenant("chat", "qwen"))
	s := waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable })
	key := string(s.Data[chat.EnvKeys])
	s.Data[chat.EnvKeys] = []byte("sk-hijacked")
	if err := env.Client.Update(ctx, s); err != nil {
		t.Fatal(err)
	}
	waitConnection(t, env, func(s *corev1.Secret, _ config) bool { return string(s.Data[chat.EnvKeys]) == key })
}

func TestChatConnectionIgnoresAForeignCopy(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	// A Secret squatting the copy name before the operator exports: the
	// ApiKey reports ExportConflict and its value is never published.
	create(t, env.Client, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: chat.Namespace, Name: chat.CopyName("chat")},
		Data:       map[string][]byte{apikey.SecretKey: []byte("sk-planted")},
	})
	create(t, env.Client, chatTenant("chat", "qwen"))
	testutil.Eventually(t, timeout, func() bool {
		var ak v1alpha1.ApiKey
		if env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-chat", Name: chat.KeyName}, &ak) != nil {
			return false
		}
		for _, c := range ak.Status.Conditions {
			if c.Type == v1alpha1.ConditionReady && c.Reason == v1alpha1.ReasonExportConflict {
				return true
			}
		}
		return false
	})
	if s := mustSecret(t, env); len(s.Data[chat.EnvKeys]) != 0 || configOf(t, s).Enable {
		t.Errorf("connection published from a Secret the operator did not export")
	}
}

func TestChatConnectionHasASingleTenant(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, chatTenant("alpha", "qwen"))
	waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable && c.PrefixID == "alpha" })
	time.Sleep(1100 * time.Millisecond) // creationTimestamp has a one-second resolution
	create(t, env.Client, chatTenant("beta", "qwen"))

	testutil.Eventually(t, timeout, func() bool {
		return hasTenantEvent(t, env.Client, "beta", corev1.EventTypeWarning, v1alpha1.ReasonChatTenantIgnored)
	})
	var keys v1alpha1.ApiKeyList
	if err := env.Client.List(ctx, &keys, client.MatchingLabels{chat.LabelChat: "true"}); err != nil {
		t.Fatal(err)
	}
	if len(keys.Items) != 1 || keys.Items[0].Namespace != "tenant-alpha" {
		t.Fatalf("%d chat ApiKeys, want only tenant-alpha/chat", len(keys.Items))
	}
	if c := configOf(t, mustSecret(t, env)); c.PrefixID != "alpha" {
		t.Errorf("prefix_id %q, want alpha (the oldest tenant)", c.PrefixID)
	}

	// alpha gives the chat up: beta takes it, alpha's key and copy go.
	var tn v1alpha1.Tenant
	if err := env.Client.Get(ctx, client.ObjectKey{Name: "alpha"}, &tn); err != nil {
		t.Fatal(err)
	}
	tn.Spec.Chat = nil
	if err := env.Client.Update(ctx, &tn); err != nil {
		t.Fatal(err)
	}
	s := waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable && c.PrefixID == "beta" })
	if string(s.Data[chat.EnvKeys]) != copyValue(env.Client, "beta") {
		t.Error("OPENAI_API_KEYS is not the key of tenant-beta/chat")
	}
	testutil.Eventually(t, timeout, func() bool {
		var ak v1alpha1.ApiKey
		gone := apierrors.IsNotFound(env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-alpha", Name: chat.KeyName}, &ak))
		return gone && copyValue(env.Client, "alpha") == ""
	})
}

// ApiKeys this reconciler did not make (another name, or no Tenant controller
// reference) are never deleted, even with the jazo.ai/chat label.
func TestChatConnectionLeavesForeignLabelledKeysAlone(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, &v1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Spec: v1alpha1.TenantSpec{AllowedModels: []string{"qwen"}}})
	testutil.Eventually(t, timeout, func() bool {
		var ns corev1.Namespace
		return env.Client.Get(ctx, client.ObjectKey{Name: "tenant-other"}, &ns) == nil
	})
	for _, name := range []string{"ci", chat.KeyName} {
		create(t, env.Client, &v1alpha1.ApiKey{
			ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-other", Name: name, Labels: map[string]string{chat.LabelChat: "true"}},
			Spec:       v1alpha1.ApiKeySpec{Name: name},
		})
	}
	create(t, env.Client, chatTenant("chat", "qwen"))
	waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable && c.PrefixID == "chat" })
	time.Sleep(2 * time.Second)
	for _, name := range []string{"ci", chat.KeyName} {
		var ak v1alpha1.ApiKey
		if err := env.Client.Get(ctx, client.ObjectKey{Namespace: "tenant-other", Name: name}, &ak); err != nil || !ak.DeletionTimestamp.IsZero() {
			t.Errorf("foreign ApiKey tenant-other/%s deleted (err %v)", name, err)
		}
	}
}

// ChatTenantIgnored is emitted when a tenant starts being ignored, not at
// every reconcile.
func TestChatConnectionReportsAnIgnoredTenantOnce(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, chatTenant("alpha", "qwen"))
	waitConnection(t, env, func(_ *corev1.Secret, c config) bool { return c.Enable && c.PrefixID == "alpha" })
	time.Sleep(1100 * time.Millisecond)
	create(t, env.Client, chatTenant("beta", "qwen"))
	testutil.Eventually(t, timeout, func() bool {
		return hasTenantEvent(t, env.Client, "beta", corev1.EventTypeWarning, v1alpha1.ReasonChatTenantIgnored)
	})
	// Each Secret write in jazo-chat is a reconcile.
	for i := range 3 {
		create(t, env.Client, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: chat.Namespace, Name: "poke-" + string(rune('a'+i))}})
	}
	time.Sleep(2 * time.Second)
	n := 0
	for _, e := range events(t, env.Client) {
		if e.Regarding.Name == "beta" && e.Reason == v1alpha1.ReasonChatTenantIgnored {
			n++
			if e.Series != nil && e.Series.Count > 1 {
				t.Errorf("ChatTenantIgnored repeated %d times", e.Series.Count)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d ChatTenantIgnored events for beta, want 1", n)
	}
}
