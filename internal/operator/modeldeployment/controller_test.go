// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/modeldeployment"
	"jazo.ai/platform/internal/operator/testutil"
)

// timeout bounds every wait of this suite.
const timeout = 20 * time.Second

const (
	ns      = "jazo-models"
	model   = "qwen2.5-0.5b-instruct"
	ggufSHA = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	ggufURL = "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf"
)

var (
	serviceMonitorGVK = schema.GroupVersionKind{Group: "monitoring.coreos.com", Version: "v1", Kind: "ServiceMonitor"}
	scaledObjectGVK   = schema.GroupVersionKind{Group: "keda.sh", Version: "v1alpha1", Kind: "ScaledObject"}
)

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()
	if err := c.Create(context.Background(), obj); err != nil {
		t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
	}
}

// start starts an Env whose namespace ns exists.
func start(t *testing.T, opts ...testutil.Option) *testutil.Env {
	t.Helper()
	env := testutil.Start(t, opts...)
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
	return env
}

func newMD(name, modelName string, aliases ...string) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       v1alpha1.ModelDeploymentSpec{Model: modelName, Aliases: aliases},
	}
}

func getMD(c client.Client, name string) (*v1alpha1.ModelDeployment, error) {
	var md v1alpha1.ModelDeployment
	err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &md)
	return &md, err
}

// waitMD waits for ModelDeployment name to satisfy cond and returns it.
func waitMD(t *testing.T, c client.Client, name string, cond func(*v1alpha1.ModelDeployment) bool) *v1alpha1.ModelDeployment {
	t.Helper()
	var got *v1alpha1.ModelDeployment
	testutil.Eventually(t, timeout, func() bool {
		md, err := getMD(c, name)
		if err != nil || !cond(md) {
			return false
		}
		got = md
		return true
	})
	return got
}

func hasCondition(typ string, status metav1.ConditionStatus, reason string) func(*v1alpha1.ModelDeployment) bool {
	return func(md *v1alpha1.ModelDeployment) bool {
		c := meta.FindStatusCondition(md.Status.Conditions, typ)
		return c != nil && c.Status == status && c.Reason == reason && c.ObservedGeneration == md.Generation
	}
}

var isReady = hasCondition(v1alpha1.ConditionReady, metav1.ConditionTrue, v1alpha1.ReasonReconciled)

func get(t *testing.T, c client.Client, name string, obj client.Object) {
	t.Helper()
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, obj); err != nil {
		t.Fatalf("get %T %s: %v", obj, name, err)
	}
}

func getUnstructured(c client.Client, gvk schema.GroupVersionKind, name string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	return u, c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, u)
}

// assertChild checks the labels and the controller reference of a rendered object.
func assertChild(t *testing.T, obj metav1.Object, md *v1alpha1.ModelDeployment) {
	t.Helper()
	if got := obj.GetLabels()["jazo.ai/model"]; got != md.Name {
		t.Errorf("%s: label jazo.ai/model = %q, want %q", obj.GetName(), got, md.Name)
	}
	ref := metav1.GetControllerOf(obj)
	if ref == nil || ref.UID != md.UID || ref.Kind != "ModelDeployment" {
		t.Errorf("%s: controller reference = %+v, want ModelDeployment %s", obj.GetName(), ref, md.Name)
	}
}

func nested(t *testing.T, u *unstructured.Unstructured, fields ...string) any {
	t.Helper()
	v, ok, err := unstructured.NestedFieldNoCopy(u.Object, fields...)
	if err != nil || !ok {
		t.Fatalf("%s %s: field %s missing (%v)", u.GetKind(), u.GetName(), strings.Join(fields, "."), err)
	}
	return v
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

// id is the LiteLLM model ID of served name of ModelDeployment ns/name.
func id(name, served string) string { return modeldeployment.ModelIDFor(ns, name, served) }

func modelIDs(env *testutil.Env) []string {
	var ids []string
	for _, m := range env.LiteLLM.Models() {
		ids = append(ids, m.ID)
	}
	return ids
}

// poke changes an annotation of the ModelDeployment to trigger a reconcile.
func poke(t *testing.T, c client.Client, name, value string) {
	t.Helper()
	md, err := getMD(c, name)
	if err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(md.DeepCopy())
	if md.Annotations == nil {
		md.Annotations = map[string]string{}
	}
	md.Annotations["test.jazo.ai/poke"] = value
	if err := c.Patch(context.Background(), md, patch); err != nil {
		t.Fatal(err)
	}
}

func hasEvent(c client.Client, name, typ, reason string) bool {
	var list eventsv1.EventList
	if err := c.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		return false
	}
	for _, e := range list.Items {
		if e.Regarding.Kind == "ModelDeployment" && e.Regarding.Name == name && e.Type == typ && e.Reason == reason {
			return true
		}
	}
	return false
}

func TestModelDeploymentRendersLlamaCppObjects(t *testing.T) {
	env := start(t)
	md := newMD("qwen", model)
	md.Spec.Autoscaling = v1alpha1.Autoscaling{MinReplicas: 1, MaxReplicas: 3, QueueTarget: 6}
	create(t, env.Client, md)
	md = waitMD(t, env.Client, "qwen", isReady)

	if md.Status.Endpoint != "http://qwen.jazo-models.svc:8080" {
		t.Errorf("status.endpoint = %q", md.Status.Endpoint)
	}
	if md.Status.Phase != "Pending" {
		t.Errorf("status.phase = %q, want Pending (no pod under envtest)", md.Status.Phase)
	}

	var pvc corev1.PersistentVolumeClaim
	get(t, env.Client, "qwen-model-cache", &pvc)
	assertChild(t, &pvc, md)
	if got := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; got.Cmp(resource.MustParse("2Gi")) != 0 ||
		!slices.Equal(pvc.Spec.AccessModes, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}) {
		t.Errorf("PVC: storage %s, access modes %v; want 2Gi ReadWriteOnce", got.String(), pvc.Spec.AccessModes)
	}

	var dep appsv1.Deployment
	get(t, env.Client, "qwen", &dep)
	assertChild(t, &dep, md)
	if dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("strategy = %q, want Recreate", dep.Spec.Strategy.Type)
	}
	// The download init container runs as non-root (curlimages/curl, uid
	// 100): a block volume (Scaleway CSI) is root-owned, so the pod needs an
	// fsGroup to write the model cache (first cloud install).
	if psc := dep.Spec.Template.Spec.SecurityContext; psc == nil || psc.FSGroup == nil || *psc.FSGroup != modeldeployment.CacheFSGroup ||
		psc.FSGroupChangePolicy == nil || *psc.FSGroupChangePolicy != corev1.FSGroupChangeOnRootMismatch {
		t.Errorf("pod securityContext = %+v, want fsGroup %d, fsGroupChangePolicy OnRootMismatch", psc, modeldeployment.CacheFSGroup)
	}
	selector := map[string]string{"app.kubernetes.io/name": "llamacpp", "app.kubernetes.io/instance": "qwen"}
	for k, v := range selector {
		if dep.Spec.Selector.MatchLabels[k] != v || dep.Spec.Template.Labels[k] != v {
			t.Errorf("selector/template label %s: %q/%q, want %q", k, dep.Spec.Selector.MatchLabels[k], dep.Spec.Template.Labels[k], v)
		}
	}
	if dep.Spec.Template.Labels["jazo.ai/model"] != "qwen" {
		t.Errorf("pod label jazo.ai/model = %q, want qwen", dep.Spec.Template.Labels["jazo.ai/model"])
	}
	pod := dep.Spec.Template.Spec
	if len(pod.InitContainers) != 1 || len(pod.Containers) != 1 {
		t.Fatalf("containers: %d init, %d main; want 1 and 1", len(pod.InitContainers), len(pod.Containers))
	}
	initC := pod.InitContainers[0]
	env1 := map[string]string{}
	for _, e := range initC.Env {
		env1[e.Name] = e.Value
	}
	wantEnv := map[string]string{
		"MODEL_URL":           ggufURL,
		"MODEL_SHA256":        ggufSHA,
		"MODEL_FILE":          "/models/qwen2.5-0.5b-instruct-q4_k_m.gguf",
		"JAZO_ALLOW_INTERNET": "false",
	}
	for k, v := range wantEnv {
		if env1[k] != v {
			t.Errorf("init env %s = %q, want %q", k, env1[k], v)
		}
	}
	if initC.Name != "fetch-model" || initC.Image != "curlimages/curl:8.23.0" ||
		initC.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Errorf("init container = %s %s %s", initC.Name, initC.Image, initC.TerminationMessagePolicy)
	}
	if len(initC.Command) != 3 || initC.Command[0] != "/bin/sh" || initC.Command[1] != "-ec" ||
		initC.Command[2] != modeldeployment.FetchScript {
		t.Errorf("init command = %q, want /bin/sh -ec FetchScript", initC.Command)
	}
	if len(initC.VolumeMounts) != 1 || initC.VolumeMounts[0].MountPath != "/models" || initC.VolumeMounts[0].ReadOnly {
		t.Errorf("init mounts = %+v, want model-cache read-write on /models", initC.VolumeMounts)
	}

	srv := pod.Containers[0]
	if srv.Name != "llama-server" || srv.Image != "ghcr.io/ggml-org/llama.cpp:server-b12182" {
		t.Errorf("server container = %s %s", srv.Name, srv.Image)
	}
	wantArgs := []string{"-m", "/models/qwen2.5-0.5b-instruct-q4_k_m.gguf", "--host", "0.0.0.0", "--port", "8080",
		"-c", "4096", "--alias", model, "--metrics"}
	if !slices.Equal(srv.Args, wantArgs) {
		t.Errorf("server args = %q\nwant %q", srv.Args, wantArgs)
	}
	if len(srv.Ports) != 1 || srv.Ports[0].Name != "http" || srv.Ports[0].ContainerPort != 8080 {
		t.Errorf("server ports = %+v", srv.Ports)
	}
	if p := srv.ReadinessProbe; p == nil || p.HTTPGet == nil || p.HTTPGet.Path != "/health" || p.HTTPGet.Port.StrVal != "http" ||
		p.PeriodSeconds != 10 || p.FailureThreshold != 3 {
		t.Errorf("readiness probe = %+v", srv.ReadinessProbe)
	}
	req, lim := srv.Resources.Requests, srv.Resources.Limits
	if req.Cpu().Cmp(resource.MustParse("100m")) != 0 || req.Memory().Cmp(resource.MustParse("640Mi")) != 0 ||
		lim.Memory().Cmp(resource.MustParse("2Gi")) != 0 || !lim.Cpu().IsZero() {
		t.Errorf("resources = requests %v limits %v; want 100m/640Mi, memory limit 2Gi, no CPU limit", req, lim)
	}
	if len(srv.VolumeMounts) != 1 || srv.VolumeMounts[0].MountPath != "/models" || !srv.VolumeMounts[0].ReadOnly {
		t.Errorf("server mounts = %+v, want model-cache read-only on /models", srv.VolumeMounts)
	}
	if len(pod.Volumes) != 1 || pod.Volumes[0].PersistentVolumeClaim == nil ||
		pod.Volumes[0].PersistentVolumeClaim.ClaimName != "qwen-model-cache" {
		t.Errorf("volumes = %+v, want the PVC qwen-model-cache", pod.Volumes)
	}

	var svc corev1.Service
	get(t, env.Client, "qwen", &svc)
	assertChild(t, &svc, md)
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Name != "http" || svc.Spec.Ports[0].Port != 8080 ||
		svc.Spec.Ports[0].TargetPort.StrVal != "http" {
		t.Errorf("service ports = %+v", svc.Spec.Ports)
	}
	for k, v := range selector {
		if svc.Spec.Selector[k] != v {
			t.Errorf("service selector %s = %q, want %q", k, svc.Spec.Selector[k], v)
		}
	}

	sm, err := getUnstructured(env.Client, serviceMonitorGVK, "qwen")
	if err != nil {
		t.Fatalf("ServiceMonitor: %v", err)
	}
	assertChild(t, sm, md)
	if got := nested(t, sm, "spec", "selector", "matchLabels"); !equalMap(got, selector) {
		t.Errorf("ServiceMonitor selector = %v, want %v", got, selector)
	}
	eps := nested(t, sm, "spec", "endpoints").([]any)
	if len(eps) != 1 || !equalMap(eps[0], map[string]string{"port": "http", "path": "/metrics", "interval": "30s"}) {
		t.Errorf("ServiceMonitor endpoints = %v", eps)
	}

	so, err := getUnstructured(env.Client, scaledObjectGVK, "qwen")
	if err != nil {
		t.Fatalf("ScaledObject: %v", err)
	}
	assertChild(t, so, md)
	if got := nested(t, so, "spec", "scaleTargetRef"); !equalMap(got, map[string]string{"kind": "Deployment", "name": "qwen"}) {
		t.Errorf("scaleTargetRef = %v", got)
	}
	for field, want := range map[string]int64{"minReplicaCount": 1, "maxReplicaCount": 3, "pollingInterval": 15} {
		if got := nested(t, so, "spec", field); got != want {
			t.Errorf("ScaledObject %s = %v, want %d", field, got, want)
		}
	}
	triggers := nested(t, so, "spec", "triggers").([]any)
	wantMeta := map[string]string{
		"serverAddress":       "http://kube-prometheus-stack-prometheus.jazo-monitoring.svc:9090",
		"query":               `sum(llamacpp:requests_deferred{namespace="jazo-models",pod=~"qwen-.*"})`,
		"threshold":           "6",
		"activationThreshold": "1",
	}
	if len(triggers) != 1 || triggers[0].(map[string]any)["type"] != "prometheus" ||
		!equalMap(triggers[0].(map[string]any)["metadata"], wantMeta) {
		t.Errorf("ScaledObject triggers = %v, want one prometheus trigger with %v", triggers, wantMeta)
	}
}

// equalMap reports whether the unstructured map got holds exactly the string values of want.
func equalMap(got any, want map[string]string) bool {
	m, ok := got.(map[string]any)
	if !ok || len(m) != len(want) {
		return false
	}
	for k, v := range want {
		if m[k] != v {
			return false
		}
	}
	return true
}

func TestModelDeploymentRegistersModelAndAliases(t *testing.T) {
	env := start(t)
	create(t, env.Client, newMD("qwen", model, "chat-default"))
	waitMD(t, env.Client, "qwen", isReady)

	want := []litellm.Model{
		{ID: id("qwen", "chat-default"), Name: "chat-default", Provider: "openai", APIBase: "http://qwen.jazo-models.svc:8080/v1", MaxTokens: 1024},
		{ID: id("qwen", model), Name: model, Provider: "openai", APIBase: "http://qwen.jazo-models.svc:8080/v1", MaxTokens: 1024},
	}
	slices.SortFunc(want, func(a, b litellm.Model) int { return strings.Compare(a.ID, b.ID) })
	if got := env.LiteLLM.Models(); !slices.EqualFunc(got, want, func(a, b litellm.Model) bool {
		return a.ID == b.ID && a.Name == b.Name && a.Provider == b.Provider && a.APIBase == b.APIBase && a.Mode == "" && len(a.Params) == 0 &&
			a.MaxTokens == b.MaxTokens && a.ReasoningEffort == ""
	}) {
		t.Errorf("LiteLLM models = %+v\nwant %+v", got, want)
	}

	// Further reconciles find the models registered and change nothing.
	md, _ := getMD(env.Client, "qwen")
	poke(t, env.Client, "qwen", "1")
	testutil.Eventually(t, timeout, func() bool {
		return count(env.Journal.Entries(), "LiteLLM.ListModels") >= 3
	})
	if n := count(env.Journal.Entries(), "LiteLLM.UpsertModel"); n != 2 {
		t.Errorf("UpsertModel calls = %d, want 2 (one per served name)", n)
	}
	after, _ := getMD(env.Client, "qwen")
	if after.Status.Phase != md.Status.Phase || !slices.EqualFunc(after.Status.Conditions, md.Status.Conditions,
		func(a, b metav1.Condition) bool { return a == b }) {
		t.Errorf("status changed on an idle reconcile: %+v -> %+v", md.Status, after.Status)
	}
}

// An embedding model of the committed catalogue (task embed, J2d) runs
// llama-server with --embeddings and no chat flag, sized for bge-m3, and is
// registered in LiteLLM under every served name with model_info.mode
// embedding.
func TestEmbeddingModelRendersAndRegisters(t *testing.T) {
	const embedModel = "bge-m3"
	env := start(t)
	create(t, env.Client, newMD("embed-default", embedModel, "embed-default"))
	waitMD(t, env.Client, "embed-default", isReady)

	var dep appsv1.Deployment
	get(t, env.Client, "embed-default", &dep)
	srv := dep.Spec.Template.Spec.Containers[0]
	wantArgs := []string{"-m", "/models/bge-m3-q8_0.gguf", "--host", "0.0.0.0", "--port", "8080",
		"-c", "8192", "-b", "2048", "-ub", "2048", "--embeddings", "--alias", embedModel, "--metrics"}
	if !slices.Equal(srv.Args, wantArgs) {
		t.Errorf("server args = %q\nwant %q", srv.Args, wantArgs)
	}
	for _, a := range srv.Args {
		if strings.HasPrefix(a, "--chat-template") || a == "--jinja" || a == "--reasoning-format" {
			t.Errorf("server args %q carry the chat flag %s", srv.Args, a)
		}
	}
	req, lim := srv.Resources.Requests, srv.Resources.Limits
	if req.Cpu().Cmp(resource.MustParse("100m")) != 0 || req.Memory().Cmp(resource.MustParse("640Mi")) != 0 ||
		lim.Memory().Cmp(resource.MustParse("1536Mi")) != 0 || !lim.Cpu().IsZero() {
		t.Errorf("resources = requests %v limits %v; want 100m/640Mi, memory limit 1536Mi, no CPU limit", req, lim)
	}

	got := env.LiteLLM.Models()
	if len(got) != 2 {
		t.Fatalf("LiteLLM models = %+v, want bge-m3 and embed-default", got)
	}
	for _, m := range got {
		if m.ID != id("embed-default", m.Name) || m.Mode != litellm.ModeEmbedding || m.Provider != "openai" ||
			m.APIBase != "http://embed-default.jazo-models.svc:8080/v1" {
			t.Errorf("LiteLLM model = %+v, want an openai embedding model on the llama-server of embed-default", m)
		}
	}
}

// Review Focus 3: an alias belongs to the oldest declarer; the newer one
// reports the conflict and takes the alias over once the owner is gone. With
// a one-hour retry delay (no periodic phase observation), the takeover within
// the test timeout proves the deletion of the owner enqueues the newer one.
func TestAliasConflictGoesToNewest(t *testing.T) {
	env := start(t, func(o *operator.Options) { o.RetryAfter = time.Hour })
	// Names sort the other way round: only creationTimestamp makes zz-older the owner.
	create(t, env.Client, newMD("zz-older", model, "chat-default"))
	waitMD(t, env.Client, "zz-older", isReady)
	time.Sleep(1100 * time.Millisecond) // creationTimestamp has a one-second resolution
	create(t, env.Client, newMD("aa-newer", model, "chat-default", "chat-small"))

	newer := waitMD(t, env.Client, "aa-newer",
		hasCondition(v1alpha1.ConditionAliasConflict, metav1.ConditionTrue, v1alpha1.ReasonAliasConflict))
	// Both are shared instances of the same model: the model name conflicts
	// like an alias, so LiteLLM never load-balances one name across them.
	msg := meta.FindStatusCondition(newer.Status.Conditions, v1alpha1.ConditionAliasConflict).Message
	if !strings.Contains(msg, `"chat-default"`) || !strings.Contains(msg, `"`+model+`"`) ||
		!strings.Contains(msg, "jazo-models/zz-older") || strings.Contains(msg, "chat-small") {
		t.Errorf("AliasConflict message = %q, want it to name chat-default, %s and their owner jazo-models/zz-older only", msg, model)
	}
	waitMD(t, env.Client, "aa-newer", isReady) // an alias conflict does not affect Ready
	if hasCondition(v1alpha1.ConditionAliasConflict, metav1.ConditionTrue, v1alpha1.ReasonAliasConflict)(mustMD(t, env, "zz-older")) {
		t.Error("the older ModelDeployment reports an alias conflict")
	}
	ids := modelIDs(env)
	if !slices.Contains(ids, id("zz-older", "chat-default")) || slices.Contains(ids, id("aa-newer", "chat-default")) ||
		!slices.Contains(ids, id("zz-older", model)) || slices.Contains(ids, id("aa-newer", model)) ||
		!slices.Contains(ids, id("aa-newer", "chat-small")) {
		t.Errorf("LiteLLM model IDs = %v, want chat-default and the model name registered by zz-older only, chat-small by aa-newer", ids)
	}
	if !hasEvent(env.Client, "aa-newer", corev1.EventTypeWarning, v1alpha1.ReasonAliasConflict) {
		t.Error("no AliasConflict warning event on aa-newer")
	}

	// Let the reconciles that aa-newer triggered by its own writes drain, so
	// that only the deletion of zz-older can enqueue it again.
	time.Sleep(2 * time.Second)
	if err := env.Client.Delete(context.Background(), newMD("zz-older", model)); err != nil {
		t.Fatal(err)
	}
	waitMD(t, env.Client, "aa-newer", func(md *v1alpha1.ModelDeployment) bool {
		return meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionAliasConflict) == nil
	})
	testutil.Eventually(t, timeout, func() bool {
		ids := modelIDs(env)
		return slices.Contains(ids, id("aa-newer", "chat-default")) && slices.Contains(ids, id("aa-newer", model)) &&
			!slices.Contains(ids, id("zz-older", "chat-default")) && !slices.Contains(ids, id("zz-older", model))
	})
}

func mustMD(t *testing.T, env *testutil.Env, name string) *v1alpha1.ModelDeployment {
	t.Helper()
	md, err := getMD(env.Client, name)
	if err != nil {
		t.Fatal(err)
	}
	return md
}

func TestUnknownCatalogEntrySetsCondition(t *testing.T) {
	env := start(t)
	create(t, env.Client, newMD("ghost", "no-such-model", "chat-default"))
	md := waitMD(t, env.Client, "ghost", hasCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonUnknownModel))
	if c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady); !strings.Contains(c.Message, `"no-such-model"`) {
		t.Errorf("Ready message = %q, want it to name the model", c.Message)
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "ghost"}, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("Deployment of an unknown model: err = %v, want not found", err)
	}
	if n := count(env.Journal.Entries(), "LiteLLM.UpsertModel"); n != 0 {
		t.Errorf("UpsertModel calls = %d, want 0", n)
	}
	if !hasEvent(env.Client, "ghost", corev1.EventTypeWarning, v1alpha1.ReasonUnknownModel) {
		t.Error("no UnknownModel warning event")
	}
}

func TestModelDeploymentDeleteUnregisters(t *testing.T) {
	env := start(t)
	create(t, env.Client, newMD("qwen", model, "chat-default"))
	waitMD(t, env.Client, "qwen", isReady)

	mark := len(env.Journal.Entries())
	if err := env.Client.Delete(context.Background(), newMD("qwen", model)); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		_, err := getMD(env.Client, "qwen")
		return apierrors.IsNotFound(err)
	})
	if n := count(env.Journal.Entries()[mark:], "LiteLLM.DeleteModel"); n < 2 {
		t.Errorf("DeleteModel calls after deletion = %d (%v), want one per registered ID", n, env.Journal.Entries()[mark:])
	}
	if ids := modelIDs(env); len(ids) != 0 {
		t.Errorf("LiteLLM models left = %v, want none", ids)
	}
	// envtest runs no garbage collector: the finalizer deletes the children.
	// The PVC keeps the kubernetes.io/pvc-protection finalizer of the absent
	// controller manager, so it may stay terminating.
	gone := func(obj client.Object) bool {
		err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: obj.GetName()}, obj)
		return apierrors.IsNotFound(err) || (err == nil && obj.GetDeletionTimestamp() != nil)
	}
	sm, so := &unstructured.Unstructured{}, &unstructured.Unstructured{}
	sm.SetGroupVersionKind(serviceMonitorGVK)
	so.SetGroupVersionKind(scaledObjectGVK)
	for _, obj := range []client.Object{
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "qwen"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "qwen"}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "qwen-model-cache"}},
		sm, so,
	} {
		if obj.GetName() == "" {
			obj.SetName("qwen")
		}
		if !gone(obj) {
			t.Errorf("%T %s still present after the deletion", obj, obj.GetName())
		}
	}
}

// Review Focus 2: a LiteLLM outage is reported and recovered from without intervention.
func TestLiteLLMDownRetries(t *testing.T) {
	env := start(t)
	env.LiteLLM.SetDown(true)
	create(t, env.Client, newMD("qwen", model, "chat-default"))
	waitMD(t, env.Client, "qwen", hasCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable))
	// The workload does not depend on LiteLLM: it is rendered regardless.
	var dep appsv1.Deployment
	get(t, env.Client, "qwen", &dep)
	if !hasEvent(env.Client, "qwen", corev1.EventTypeWarning, v1alpha1.ReasonLiteLLMUnavailable) {
		t.Error("no LiteLLMUnavailable warning event")
	}

	env.LiteLLM.SetDown(false)
	waitMD(t, env.Client, "qwen", isReady)
	if ids := modelIDs(env); len(ids) != 2 {
		t.Errorf("LiteLLM models after recovery = %v, want 2", ids)
	}
}

func TestModelDeploymentDeleteDuringOutageKeepsFinalizer(t *testing.T) {
	env := start(t)
	create(t, env.Client, newMD("qwen", model))
	waitMD(t, env.Client, "qwen", isReady)
	env.LiteLLM.SetDown(true)
	if err := env.Client.Delete(context.Background(), newMD("qwen", model)); err != nil {
		t.Fatal(err)
	}
	waitMD(t, env.Client, "qwen", hasCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonLiteLLMUnavailable))
	if md := mustMD(t, env, "qwen"); !slices.Contains(md.Finalizers, modeldeployment.Finalizer) {
		t.Fatalf("finalizers during the outage = %v, want %s", md.Finalizers, modeldeployment.Finalizer)
	}
	env.LiteLLM.SetDown(false)
	testutil.Eventually(t, timeout, func() bool {
		_, err := getMD(env.Client, "qwen")
		return apierrors.IsNotFound(err)
	})
	if ids := modelIDs(env); len(ids) != 0 {
		t.Errorf("LiteLLM models left = %v, want none", ids)
	}
}

// The phase follows the pods (init container running or failed) and the
// ready replicas of the Deployment. envtest runs no kubelet nor Deployment
// controller: the test writes their status.
func TestModelDeploymentPhaseFollowsPodsAndDeployment(t *testing.T) {
	env := start(t)
	ctx := context.Background()
	create(t, env.Client, newMD("qwen", model))
	waitMD(t, env.Client, "qwen", func(md *v1alpha1.ModelDeployment) bool { return isReady(md) && md.Status.Phase == "Pending" })

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "qwen-abc", Labels: map[string]string{
			"app.kubernetes.io/name": "llamacpp", "app.kubernetes.io/instance": "qwen", "jazo.ai/model": "qwen",
		}},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "fetch-model", Image: "curlimages/curl:8.23.0"}},
			Containers:     []corev1.Container{{Name: "llama-server", Image: "ghcr.io/ggml-org/llama.cpp:server-b12182"}},
		},
	}
	create(t, env.Client, pod)
	setInit := func(state corev1.ContainerState) {
		t.Helper()
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "fetch-model", Image: pod.Spec.InitContainers[0].Image, State: state}}
		if err := env.Client.Status().Update(ctx, pod); err != nil {
			t.Fatal(err)
		}
	}
	setInit(corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}})
	waitMD(t, env.Client, "qwen", func(md *v1alpha1.ModelDeployment) bool { return md.Status.Phase == "Downloading" })

	setInit(corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error",
		Message: "allowInternet est désactivé et aucun miroir n'est configuré : impossible de télécharger le modèle"}})
	waitMD(t, env.Client, "qwen", func(md *v1alpha1.ModelDeployment) bool { return md.Status.Phase == "Failed" })
	testutil.Eventually(t, timeout, func() bool {
		var list eventsv1.EventList
		if env.Client.List(ctx, &list, client.InNamespace(ns)) != nil {
			return false
		}
		return slices.ContainsFunc(list.Items, func(e eventsv1.Event) bool {
			return e.Regarding.Name == "qwen" && e.Reason == modeldeployment.ReasonDownloadFailed &&
				strings.Contains(e.Note, "allowInternet est désactivé")
		})
	})

	var dep appsv1.Deployment
	get(t, env.Client, "qwen", &dep)
	patch := client.MergeFrom(dep.DeepCopy())
	dep.Status.Replicas, dep.Status.ReadyReplicas = 1, 1
	if err := env.Client.Status().Patch(ctx, &dep, patch); err != nil {
		t.Fatal(err)
	}
	waitMD(t, env.Client, "qwen", func(md *v1alpha1.ModelDeployment) bool {
		return md.Status.Phase == "Running" && md.Status.ReadyReplicas == 1
	})
}

// A ModelDeployment in a tenant namespace is a dedicated instance: its model is
// served as <tenant>/<model>, so it neither conflicts with nor joins the shared
// instance of the same model.
func TestDedicatedInstanceServesTenantScopedName(t *testing.T) {
	env := start(t)
	create(t, env.Client, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "tenant-acme", Labels: map[string]string{"jazo.ai/tenant": "acme"},
	}})
	create(t, env.Client, newMD("shared", model))
	waitMD(t, env.Client, "shared", isReady)
	dedicated := newMD("qwen", model)
	dedicated.Namespace = "tenant-acme"
	create(t, env.Client, dedicated)
	testutil.Eventually(t, timeout, func() bool {
		var md v1alpha1.ModelDeployment
		return env.Client.Get(context.Background(), client.ObjectKey{Namespace: "tenant-acme", Name: "qwen"}, &md) == nil && isReady(&md)
	})

	want := map[string]string{
		id("shared", model): model,
		modeldeployment.ModelIDFor("tenant-acme", "qwen", "acme/"+model): "acme/" + model,
	}
	got := map[string]string{}
	for _, m := range env.LiteLLM.Models() {
		got[m.ID] = m.Name
	}
	if len(got) != len(want) {
		t.Fatalf("LiteLLM models = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("LiteLLM models = %v, want %v", got, want)
		}
	}
	if c := meta.FindStatusCondition(mustMD(t, env, "shared").Status.Conditions, v1alpha1.ConditionAliasConflict); c != nil {
		t.Errorf("shared: unexpected AliasConflict %q", c.Message)
	}
	if mdA, err := getMDIn(env.Client, "tenant-acme", "qwen"); err != nil ||
		meta.FindStatusCondition(mdA.Status.Conditions, v1alpha1.ConditionAliasConflict) != nil {
		t.Errorf("dedicated instance: err %v or unexpected AliasConflict", err)
	}
}

func getMDIn(c client.Client, namespace, name string) (*v1alpha1.ModelDeployment, error) {
	var md v1alpha1.ModelDeployment
	err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &md)
	return &md, err
}

func TestRemovingAliasDeregistersIt(t *testing.T) {
	env := start(t)
	create(t, env.Client, newMD("qwen", model, "chat-default"))
	waitMD(t, env.Client, "qwen", isReady)
	md := mustMD(t, env, "qwen")
	patch := client.MergeFrom(md.DeepCopy())
	md.Spec.Aliases = nil
	if err := env.Client.Patch(context.Background(), md, patch); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, timeout, func() bool {
		return slices.Equal(modelIDs(env), []string{id("qwen", model)})
	})
}

func TestAllowInternetReachesInitContainer(t *testing.T) {
	env := start(t, func(o *operator.Options) { o.ClusterVars = map[string]string{"JAZO_ALLOW_INTERNET": "true"} })
	create(t, env.Client, newMD("qwen", model))
	waitMD(t, env.Client, "qwen", isReady)
	var dep appsv1.Deployment
	get(t, env.Client, "qwen", &dep)
	for _, e := range dep.Spec.Template.Spec.InitContainers[0].Env {
		if e.Name == "JAZO_ALLOW_INTERNET" {
			if e.Value != "true" {
				t.Errorf("JAZO_ALLOW_INTERNET = %q, want true", e.Value)
			}
			return
		}
	}
	t.Error("init container has no JAZO_ALLOW_INTERNET")
}

// With AllowInternet, the pods of a ModelDeployment get a NetworkPolicy
// allowing HTTPS/HTTP egress: tenant namespaces deny egress by default and
// the init container must download the weights.
func TestDownloadPolicyFollowsAllowInternet(t *testing.T) {
	t.Run("allowed", func(t *testing.T) {
		env := start(t, func(o *operator.Options) { o.ClusterVars = map[string]string{"JAZO_ALLOW_INTERNET": "true"} })
		create(t, env.Client, newMD("qwen", model))
		md := waitMD(t, env.Client, "qwen", isReady)
		var np networkingv1.NetworkPolicy
		get(t, env.Client, "qwen-download", &np)
		assertChild(t, &np, md)
		if got := np.Spec.PodSelector.MatchLabels; len(got) != 1 || got["jazo.ai/model"] != "qwen" {
			t.Errorf("podSelector = %v, want jazo.ai/model=qwen", got)
		}
		if !slices.Equal(np.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}) {
			t.Errorf("policyTypes = %v, want [Egress]", np.Spec.PolicyTypes)
		}
		if len(np.Spec.Egress) != 2 {
			t.Fatalf("egress rules = %d, want 2 (DNS, then HTTPS/HTTP)", len(np.Spec.Egress))
		}
		// The policy isolates the pod's egress: without a DNS rule the init
		// container cannot resolve the catalogue host (first cloud run,
		// namespace jazo-models has no other policy).
		dns := np.Spec.Egress[0]
		if len(dns.To) != 1 || dns.To[0].NamespaceSelector == nil ||
			dns.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
			t.Errorf("DNS egress to = %+v, want namespace kube-system", dns.To)
		}
		var dnsPorts []string
		for _, p := range dns.Ports {
			if p.Protocol != nil && p.Port != nil {
				dnsPorts = append(dnsPorts, string(*p.Protocol)+"/"+p.Port.String())
			}
		}
		slices.Sort(dnsPorts)
		if !slices.Equal(dnsPorts, []string{"TCP/53", "UDP/53"}) {
			t.Errorf("DNS egress ports = %v, want [TCP/53 UDP/53]", dnsPorts)
		}
		rule := np.Spec.Egress[1]
		if len(rule.To) != 1 || rule.To[0].IPBlock == nil || rule.To[0].IPBlock.CIDR != "0.0.0.0/0" {
			t.Errorf("egress to = %+v, want 0.0.0.0/0", rule.To)
		}
		var ports []int32
		for _, p := range rule.Ports {
			if p.Protocol == nil || *p.Protocol != corev1.ProtocolTCP || p.Port == nil {
				t.Errorf("egress port %+v, want TCP with a port", p)
				continue
			}
			ports = append(ports, p.Port.IntVal)
		}
		slices.Sort(ports)
		if !slices.Equal(ports, []int32{80, 443}) {
			t.Errorf("egress ports = %v, want [80 443]", ports)
		}
	})
	t.Run("offline", func(t *testing.T) {
		env := start(t)
		create(t, env.Client, newMD("qwen", model))
		waitMD(t, env.Client, "qwen", isReady)
		var np networkingv1.NetworkPolicy
		err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "qwen-download"}, &np)
		if !apierrors.IsNotFound(err) {
			t.Errorf("NetworkPolicy qwen-download: err = %v, want not found", err)
		}
	})
}

// A workload that cannot be applied must not leave Ready=True behind. The
// API server refuses to shrink a PVC: switching to a catalogue entry with a
// smaller cache makes the apply fail deterministically.
func TestApplyFailureClearsReady(t *testing.T) {
	const sha = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	cat, err := catalog.Load(strings.NewReader(`kind: ModelCatalog
models:
  - name: big
    runtime: llamacpp
    source: {url: "https://example.com/big.gguf", sha256: ` + sha + `}
    cacheSizeGiB: 3
  - name: small
    runtime: llamacpp
    source: {url: "https://example.com/small.gguf", sha256: ` + sha + `}
    cacheSizeGiB: 1
`))
	if err != nil {
		t.Fatal(err)
	}
	env := start(t, func(o *operator.Options) { o.Catalog = cat })
	create(t, env.Client, newMD("m", "big"))
	waitMD(t, env.Client, "m", isReady)

	md := mustMD(t, env, "m")
	patch := client.MergeFrom(md.DeepCopy())
	md.Spec.Model = "small"
	if err := env.Client.Patch(context.Background(), md, patch); err != nil {
		t.Fatal(err)
	}
	waitMD(t, env.Client, "m", hasCondition(v1alpha1.ConditionReady, metav1.ConditionFalse, v1alpha1.ReasonApplyFailed))
	if !hasEvent(env.Client, "m", corev1.EventTypeWarning, v1alpha1.ReasonApplyFailed) {
		t.Error("no ApplyFailed warning event")
	}
}

// A spec setting only minReplicas above 1 is accepted by the API server (no
// schema default on maxReplicas) and scales between minReplicas and
// minReplicas (ApplyDefaults); maxReplicas stays unset in the stored spec.
func TestMinReplicasAloneIsAcceptedAndBoundsScaling(t *testing.T) {
	env := start(t)
	md := newMD("qwen", model)
	md.Spec.Autoscaling = v1alpha1.Autoscaling{MinReplicas: 2}
	create(t, env.Client, md)
	md = waitMD(t, env.Client, "qwen", isReady)
	if md.Spec.Autoscaling.MaxReplicas != 0 {
		t.Errorf("stored maxReplicas = %d, want unset", md.Spec.Autoscaling.MaxReplicas)
	}
	so, err := getUnstructured(env.Client, scaledObjectGVK, "qwen")
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]int64{"minReplicaCount": 2, "maxReplicaCount": 2} {
		if got := nested(t, so, "spec", field); got != want {
			t.Errorf("ScaledObject %s = %v, want %d", field, got, want)
		}
	}

	bad := newMD("bad", model)
	bad.Spec.Autoscaling = v1alpha1.Autoscaling{MinReplicas: 3, MaxReplicas: 2}
	if err := env.Client.Create(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "maxReplicas must be >= minReplicas") {
		t.Errorf("create with maxReplicas < minReplicas: err = %v, want the CEL rejection", err)
	}
}

// "/" is reserved for the tenant-scoped names of dedicated instances: an alias
// or a model name holding one could claim another tenant's served name.
func TestSlashInAliasOrModelIsRejected(t *testing.T) {
	env := start(t)
	for name, md := range map[string]*v1alpha1.ModelDeployment{
		"alias": newMD("alias", model, "acme/"+model),
		"model": newMD("model", "acme/"+model),
	} {
		err := env.Client.Create(context.Background(), md)
		if !apierrors.IsInvalid(err) {
			t.Errorf("%s with '/': err = %v, want Invalid", name, err)
		}
		if name == "alias" && (err == nil || !strings.Contains(err.Error(), "aliases must not contain '/'")) {
			t.Errorf("alias with '/': err = %v, want the no-slash CEL message", err)
		}
	}
}
