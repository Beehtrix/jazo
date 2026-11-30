// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/modeldeployment"
	"jazo.ai/platform/internal/operator/testutil"
)

const (
	vllmModel    = "qwen2.5-7b-instruct-awq"
	vllmRepo     = "Qwen/Qwen2.5-7B-Instruct-AWQ"
	vllmRevision = "b25037543e9394b818fdfca67ab2a00ecc7dd641"
	// l4MemoryMiB is the nvidia.com/gpu.memory label of an NVIDIA L4 (GPU Feature Discovery, MiB).
	l4MemoryMiB = "23034"
	// h100MemoryMiB is the same label on an NVIDIA H100 80 GB.
	h100MemoryMiB = "81559"
)

// withKAI sets whether the KAI Scheduler is installed. The envtest CRDs
// include the KAI Queue, so the default detector reports it present.
func withKAI(present bool) testutil.Option {
	return func(o *operator.Options) { o.HasKAI = func() bool { return present } }
}

// gpuNode creates a node labelled as GPU Feature Discovery labels a GPU node;
// memMiB empty leaves the memory label out.
func gpuNode(t *testing.T, c client.Client, name, memMiB string) {
	t.Helper()
	l := map[string]string{"nvidia.com/gpu.present": "true"}
	if memMiB != "" {
		l["nvidia.com/gpu.memory"] = memMiB
	}
	create(t, c, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: l}})
}

func tenantNamespace(t *testing.T, c client.Client, tenant string) string {
	t.Helper()
	name := "tenant-" + tenant
	create(t, c, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"jazo.ai/tenant": tenant}}})
	return name
}

func getIn(t *testing.T, c client.Client, namespace, name string, obj client.Object) {
	t.Helper()
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, obj); err != nil {
		t.Fatalf("get %T %s/%s: %v", obj, namespace, name, err)
	}
}

// A vllm catalogue entry is deployed without spec.runtime (the operator
// default is llamacpp): a GPU Deployment placed by KAI in the queue of the
// owning tenant, with a GPU fraction, its Hugging Face cache, port 8000, the
// vLLM queue as scaling signal and a hosted_vllm registration.
func TestVLLMRendersFractionalWorkloadInTenantQueue(t *testing.T) {
	env := start(t, withKAI(true), func(o *operator.Options) { o.ClusterVars = map[string]string{"JAZO_ALLOW_INTERNET": "true"} })
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	tns := tenantNamespace(t, env.Client, "acme")
	md := newMD("qwen7", vllmModel, "chat-a")
	md.Namespace = tns
	md.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.5"}
	md.Spec.Autoscaling = v1alpha1.Autoscaling{MinReplicas: 1, MaxReplicas: 2, QueueTarget: 4}
	create(t, env.Client, md)
	var got *v1alpha1.ModelDeployment
	testutil.Eventually(t, timeout, func() bool {
		m, err := getMDIn(env.Client, tns, "qwen7")
		got = m
		return err == nil && isReady(m)
	})
	if got.Status.Endpoint != "http://qwen7.tenant-acme.svc:8000" {
		t.Errorf("status.endpoint = %q, want port 8000", got.Status.Endpoint)
	}

	var pvc corev1.PersistentVolumeClaim
	getIn(t, env.Client, tns, "qwen7-hf-cache", &pvc)
	assertChild(t, &pvc, got)
	if s := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; s.Cmp(resource.MustParse("20Gi")) != 0 {
		t.Errorf("hf cache PVC = %s, want 20Gi (cacheSizeGiB)", s.String())
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: tns, Name: "qwen7-model-cache"}, &corev1.PersistentVolumeClaim{}); !apierrors.IsNotFound(err) {
		t.Errorf("llama.cpp cache PVC: err = %v, want not found", err)
	}

	var dep appsv1.Deployment
	getIn(t, env.Client, tns, "qwen7", &dep)
	assertChild(t, &dep, got)
	selector := map[string]string{"app.kubernetes.io/name": "llamacpp", "app.kubernetes.io/instance": "qwen7"}
	for k, v := range selector {
		if dep.Spec.Selector.MatchLabels[k] != v {
			t.Errorf("selector %s = %q, want %q (same selector as llama.cpp: it is immutable)", k, dep.Spec.Selector.MatchLabels[k], v)
		}
	}
	tpl := dep.Spec.Template
	if tpl.Annotations["gpu-fraction"] != "0.5" {
		t.Errorf("pod annotations = %v, want gpu-fraction 0.5", tpl.Annotations)
	}
	if tpl.Labels["kai.scheduler/queue"] != "tenant-acme" {
		t.Errorf("pod label kai.scheduler/queue = %q, want tenant-acme (the queue of the owning tenant, named like its namespace)", tpl.Labels["kai.scheduler/queue"])
	}
	pod := tpl.Spec
	if pod.SchedulerName != "kai-scheduler" || pod.PriorityClassName != "jazo-inference" {
		t.Errorf("schedulerName %q, priorityClassName %q; want kai-scheduler and jazo-inference (preemptible: value < 100)", pod.SchedulerName, pod.PriorityClassName)
	}
	if pod.NodeSelector["nvidia.com/gpu.present"] != "true" {
		t.Errorf("nodeSelector = %v, want nvidia.com/gpu.present=true", pod.NodeSelector)
	}
	if !slices.ContainsFunc(pod.Tolerations, func(tl corev1.Toleration) bool {
		return tl.Key == "nvidia.com/gpu" && tl.Operator == corev1.TolerationOpExists && tl.Effect == corev1.TaintEffectNoSchedule
	}) {
		t.Errorf("tolerations = %+v, want nvidia.com/gpu Exists NoSchedule", pod.Tolerations)
	}
	if len(pod.InitContainers) != 0 || len(pod.Containers) != 1 {
		t.Fatalf("containers: %d init, %d main; want 0 and 1", len(pod.InitContainers), len(pod.Containers))
	}
	srv := pod.Containers[0]
	if srv.Image != "vllm/vllm-openai:v0.32.0" {
		t.Errorf("image = %q", srv.Image)
	}
	wantArgs := []string{
		"--model", vllmRepo, "--revision", vllmRevision, "--served-model-name", "qwen7",
		"--max-model-len", "8192", "--gpu-memory-utilization", "0.45",
		"--ignore-patterns", "original/*", "--port", "8000",
		"--quantization", "awq",
	}
	if !slices.Equal(srv.Args, wantArgs) || len(srv.Command) != 0 {
		t.Errorf("command %q, args %q\nwant no command (image entrypoint vllm serve), args %q", srv.Command, srv.Args, wantArgs)
	}
	if _, ok := srv.Resources.Limits["nvidia.com/gpu"]; ok {
		t.Errorf("limits = %v: a fractional pod must not request nvidia.com/gpu", srv.Resources.Limits)
	}
	if len(srv.Ports) != 1 || srv.Ports[0].Name != "http" || srv.Ports[0].ContainerPort != 8000 {
		t.Errorf("ports = %+v, want http 8000", srv.Ports)
	}
	if srv.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Errorf("terminationMessagePolicy = %q", srv.TerminationMessagePolicy)
	}
	if p := srv.StartupProbe; p == nil || p.HTTPGet == nil || p.HTTPGet.Path != "/health" || p.PeriodSeconds*p.FailureThreshold < 1800 || p.TimeoutSeconds != 5 {
		t.Errorf("startup probe = %+v, want /health tolerating 30 min, timeout 5 s", p)
	}
	if p := srv.ReadinessProbe; p == nil || p.HTTPGet == nil || p.HTTPGet.Path != "/health" || p.HTTPGet.Port.StrVal != "http" || p.TimeoutSeconds != 5 {
		t.Errorf("readiness probe = %+v, want /health on http, timeout 5 s", p)
	}
	if srv.LivenessProbe != nil {
		t.Errorf("liveness probe = %+v, want none (a slow model load must not be killed)", srv.LivenessProbe)
	}
	var hfHome string
	for _, e := range srv.Env {
		if e.Name == "HF_HOME" {
			hfHome = e.Value
		}
	}
	mounts := map[string]string{}
	for _, m := range srv.VolumeMounts {
		mounts[m.MountPath] = m.Name
	}
	if hfHome == "" || mounts[hfHome] == "" || mounts["/dev/shm"] == "" {
		t.Errorf("HF_HOME %q, mounts %v; want the cache on HF_HOME and /dev/shm", hfHome, mounts)
	}
	vols := map[string]corev1.Volume{}
	for _, v := range pod.Volumes {
		vols[v.Name] = v
	}
	if v := vols[mounts[hfHome]]; v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "qwen7-hf-cache" {
		t.Errorf("cache volume = %+v, want PVC qwen7-hf-cache", v)
	}
	if v := vols[mounts["/dev/shm"]]; v.EmptyDir == nil || v.EmptyDir.Medium != corev1.StorageMediumMemory ||
		v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.Cmp(resource.MustParse("2Gi")) != 0 {
		t.Errorf("shm volume = %+v, want a 2Gi memory emptyDir", v)
	}

	var svc corev1.Service
	getIn(t, env.Client, tns, "qwen7", &svc)
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8000 || svc.Spec.Ports[0].Name != "http" {
		t.Errorf("service ports = %+v, want http 8000", svc.Spec.Ports)
	}
	var np networkingv1.NetworkPolicy
	getIn(t, env.Client, tns, "qwen7-download", &np)

	so := getUnstructuredIn(t, env.Client, scaledObjectGVK, tns, "qwen7")
	triggers := nested(t, so, "spec", "triggers").([]any)
	q := triggers[0].(map[string]any)["metadata"].(map[string]any)["query"]
	if q != `sum(vllm:num_requests_running{namespace="tenant-acme",pod=~"qwen7-.*"}) + sum(vllm:num_requests_waiting{namespace="tenant-acme",pod=~"qwen7-.*"})` {
		t.Errorf("KEDA query = %v", q)
	}

	models := env.LiteLLM.Models()
	if len(models) != 2 {
		t.Fatalf("LiteLLM models = %+v, want acme/%s and chat-a", models, vllmModel)
	}
	for _, m := range models {
		if m.Provider != "hosted_vllm" || m.Upstream != "qwen7" || m.APIBase != "http://qwen7.tenant-acme.svc:8000/v1" {
			t.Errorf("LiteLLM model %+v, want hosted_vllm/qwen7 on port 8000", m)
		}
	}
}

func getUnstructuredIn(t *testing.T, c client.Client, gvk schema.GroupVersionKind, namespace, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, u); err != nil {
		t.Fatalf("get %s %s/%s: %v", gvk.Kind, namespace, name, err)
	}
	return u
}

// readyReason waits for the Ready condition of ns/name to have status and reason, and returns the ModelDeployment.
func readyReason(t *testing.T, c client.Client, namespace, name string, status metav1.ConditionStatus, reason string) *v1alpha1.ModelDeployment {
	t.Helper()
	var got *v1alpha1.ModelDeployment
	testutil.Eventually(t, timeout, func() bool {
		m, err := getMDIn(c, namespace, name)
		got = m
		return err == nil && hasCondition(v1alpha1.ConditionReady, status, reason)(m)
	})
	return got
}

func readyMessage(md *v1alpha1.ModelDeployment) string {
	if c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionReady); c != nil {
		return c.Message
	}
	return ""
}

// Without KAI, a vLLM replica asks the default scheduler for whole GPUs: an
// empty spec.gpu is one GPU, used at 90 %; no KAI queue, scheduler or priority.
func TestVLLMWholeGPUWithoutKAI(t *testing.T) {
	env := start(t, withKAI(false))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("qwen7", vllmModel))
	waitMD(t, env.Client, "qwen7", isReady)
	var dep appsv1.Deployment
	get(t, env.Client, "qwen7", &dep)
	tpl := dep.Spec.Template
	if _, ok := tpl.Annotations["gpu-fraction"]; ok {
		t.Errorf("pod annotations = %v, want no gpu-fraction", tpl.Annotations)
	}
	if _, ok := tpl.Labels["kai.scheduler/queue"]; ok || tpl.Spec.SchedulerName != "default-scheduler" || tpl.Spec.PriorityClassName != "" {
		t.Errorf("labels %v, schedulerName %q, priorityClassName %q; want the default scheduler, no queue, no priority",
			tpl.Labels, tpl.Spec.SchedulerName, tpl.Spec.PriorityClassName)
	}
	srv := tpl.Spec.Containers[0]
	if q := srv.Resources.Limits["nvidia.com/gpu"]; q.Cmp(resource.MustParse("1")) != 0 {
		t.Errorf("limits = %v, want nvidia.com/gpu 1", srv.Resources.Limits)
	}
	if i := slices.Index(srv.Args, "--gpu-memory-utilization"); i < 0 || srv.Args[i+1] != "0.9" {
		t.Errorf("args = %q, want --gpu-memory-utilization 0.9", srv.Args)
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "qwen7-download"}, &networkingv1.NetworkPolicy{}); !apierrors.IsNotFound(err) {
		t.Errorf("download policy offline: err = %v, want not found", err)
	}
}

// The serving options of a catalogue entry reach `vllm serve`: the Mistral
// format as the three flags the model card asks for, the reasoning parser by
// name, the bound on parallel sequences as a number. An entry with neither keeps the base arguments (asserted above).
func TestVLLMServingOptionsOfTheCatalogueEntry(t *testing.T) {
	env := start(t, withKAI(false))
	gpuNode(t, env.Client, "gpu-1", h100MemoryMiB)
	for name, tc := range map[string]struct {
		model string
		want  []string
	}{
		"mistral": {"mistral-small-3.2-24b-instruct", []string{"--tokenizer-mode", "mistral", "--config-format", "mistral", "--load-format", "mistral"}},
		"qwen":    {"qwen3.8-27b", []string{"--reasoning-parser", "qwen3", "--max-num-seqs", "64"}},
		"gptoss":  {"gpt-oss-120b", []string{"--reasoning-parser", "openai_gptoss"}},
	} {
		create(t, env.Client, newMD(name, tc.model))
		waitMD(t, env.Client, name, isReady)
		var dep appsv1.Deployment
		get(t, env.Client, name, &dep)
		args := dep.Spec.Template.Spec.Containers[0].Args
		// The options come last, after the base arguments ending with the port.
		i := slices.Index(args, "--port")
		if i < 0 || !slices.Equal(args[i+2:], tc.want) {
			t.Errorf("%s: args = %q, want the base arguments then %q", tc.model, args, tc.want)
		}
		if strings.Contains(strings.Join(args, " "), "--quantization") {
			t.Errorf("%s: args = %q, want no --quantization", tc.model, args)
		}
	}
}

// With KAI, a shared instance (jazo-models) goes to the queue of the default tenant.
func TestVLLMSharedInstanceUsesDefaultQueue(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	md := newMD("qwen7", vllmModel)
	md.Spec.GPU = v1alpha1.GPUSpec{Count: 1}
	create(t, env.Client, md)
	waitMD(t, env.Client, "qwen7", isReady)
	var dep appsv1.Deployment
	get(t, env.Client, "qwen7", &dep)
	if q := dep.Spec.Template.Labels["kai.scheduler/queue"]; q != "tenant-default" || dep.Spec.Template.Spec.SchedulerName != "kai-scheduler" {
		t.Errorf("queue %q, scheduler %q; want tenant-default and kai-scheduler", q, dep.Spec.Template.Spec.SchedulerName)
	}
}

// A GPU fraction is a KAI annotation: without KAI it is refused, nothing is deployed.
func TestVLLMFractionWithoutKAIIsRefused(t *testing.T) {
	env := start(t, withKAI(false))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	md := newMD("qwen7", vllmModel)
	md.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.5"}
	create(t, env.Client, md)
	got := readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonUnsupportedRuntime)
	if !strings.Contains(readyMessage(got), "les fractions de GPU exigent KAI") {
		t.Errorf("Ready message = %q", readyMessage(got))
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "qwen7"}, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("deployment: err = %v, want not found", err)
	}
}

// A gated catalogue entry is refused by the operator too: a ModelDeployment
// written with kubectl bypasses the CLI.
func TestGatedModelIsRefused(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("llama", "llama-3.1-8b-instruct"))
	got := readyReason(t, env.Client, ns, "llama", metav1.ConditionFalse, v1alpha1.ReasonGatedModel)
	if got.Status.Phase != "Failed" || readyMessage(got) != "modèle à accès restreint : non déployable" {
		t.Errorf("phase %q, message %q", got.Status.Phase, readyMessage(got))
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "llama"}, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("deployment: err = %v, want not found", err)
	}
	if len(env.LiteLLM.Models()) != 0 {
		t.Errorf("LiteLLM models = %+v, want none", env.LiteLLM.Models())
	}
}

// Review Focus 1: a GPU share too small for the model is refused before any
// Deployment (0.25 of an L4 is 5.06 GiB at 90 %, the 7B AWQ needs 10).
func TestVLLMInsufficientGPUMemoryRefusedBeforeDeployment(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	md := newMD("qwen7", vllmModel)
	md.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.25"}
	create(t, env.Client, md)
	got := readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonInsufficientGPUMemory)
	if got.Status.Phase != "Failed" || readyMessage(got) != "mémoire GPU insuffisante : 5,0 Gio disponibles, 10 Gio requis" {
		t.Errorf("phase %q, message %q", got.Status.Phase, readyMessage(got))
	}
	if !hasEvent(env.Client, "qwen7", corev1.EventTypeWarning, v1alpha1.ReasonInsufficientGPUMemory) {
		t.Error("no InsufficientGPUMemory warning event")
	}
	if err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "qwen7"}, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("deployment: err = %v, want none created", err)
	}
}

// Review Focus 2: without a GPU node the Deployment is applied anyway, the
// model is Pending/NoGPUNode, and it turns Ready by itself once a GPU node
// appears, without any change to the ModelDeployment.
func TestVLLMNoGPUNodeIsPendingThenRecoversAlone(t *testing.T) {
	env := start(t, withKAI(true))
	create(t, env.Client, newMD("qwen7", vllmModel))
	got := readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonNoGPUNode)
	if got.Status.Phase != "Pending" || readyMessage(got) != "aucun nœud GPU" {
		t.Errorf("phase %q, message %q", got.Status.Phase, readyMessage(got))
	}
	var dep appsv1.Deployment
	get(t, env.Client, "qwen7", &dep)
	if len(env.LiteLLM.Models()) != 1 {
		t.Errorf("LiteLLM models = %+v, want the model registered while it waits", env.LiteLLM.Models())
	}
	gen := got.Generation
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	got = waitMD(t, env.Client, "qwen7", isReady)
	if got.Generation != gen {
		t.Errorf("generation %d → %d: the spec must not change", gen, got.Generation)
	}
}

// Review Focus 1: a server container in a crash loop gives Failed/RuntimeCrash
// with the end of its logs (termination message, FallbackToLogsOnError).
func TestVLLMCrashLoopIsFailedWithLogTail(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("qwen7", vllmModel))
	waitMD(t, env.Client, "qwen7", isReady)
	pod := vllmPod("qwen7-abc")
	create(t, env.Client, pod)
	tail := "torch.OutOfMemoryError: CUDA out of memory. Tried to allocate 2.00 GiB"
	logs := strings.Repeat("x", 400) + tail
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "vllm", Image: pod.Spec.Containers[0].Image, RestartCount: 3,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, Reason: "Error", Message: logs,
		}},
	}}
	if err := env.Client.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	got := readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonRuntimeCrash)
	msg := readyMessage(got)
	if got.Status.Phase != "Failed" || !strings.HasSuffix(msg, tail) || !strings.Contains(msg, logs[len(logs)-300:]) ||
		strings.Contains(msg, logs[len(logs)-301:]) {
		t.Errorf("phase %q, message %q; want Failed with the last 300 characters of the logs", got.Status.Phase, msg)
	}
	if !hasEvent(env.Client, "qwen7", corev1.EventTypeWarning, v1alpha1.ReasonRuntimeCrash) {
		t.Error("no RuntimeCrash warning event")
	}
}

// A server container terminated in error right now (not waiting in
// CrashLoopBackOff), after one earlier restart, is a crash too: Failed with
// the end of its termination message.
func TestVLLMTerminatedServerIsFailedWithLogTail(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("qwen7", vllmModel))
	waitMD(t, env.Client, "qwen7", isReady)
	pod := vllmPod("qwen7-abc")
	create(t, env.Client, pod)
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "vllm", Image: pod.Spec.Containers[0].Image, RestartCount: 1,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, Reason: "Error", Message: "ValueError: No available memory for the cache blocks",
		}},
	}}
	if err := env.Client.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	got := readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonRuntimeCrash)
	if got.Status.Phase != "Failed" || !strings.HasSuffix(readyMessage(got), "ValueError: No available memory for the cache blocks") {
		t.Errorf("phase %q, message %q; want Failed with the termination message", got.Status.Phase, readyMessage(got))
	}
}

// A running model whose GPU share is then shrunk below what the weights need
// is refused, and what served it is torn down: the Deployment, the ScaledObject
// and the LiteLLM registration (no route to a model that no longer exists).
func TestVLLMInsufficientGPUMemoryTearsDownWhatWasServing(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	md := newMD("qwen7", vllmModel, "chat-a")
	md.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.5"}
	create(t, env.Client, md)
	waitMD(t, env.Client, "qwen7", isReady)
	var dep appsv1.Deployment
	get(t, env.Client, "qwen7", &dep)
	if _, err := getUnstructured(env.Client, scaledObjectGVK, "qwen7"); err != nil {
		t.Fatalf("ScaledObject before the refusal: %v", err)
	}
	if len(env.LiteLLM.Models()) == 0 {
		t.Fatal("no LiteLLM registration before the refusal")
	}

	cur := mustMD(t, env, "qwen7")
	patch := client.MergeFrom(cur.DeepCopy())
	cur.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.25"}
	if err := env.Client.Patch(context.Background(), cur, patch); err != nil {
		t.Fatal(err)
	}
	readyReason(t, env.Client, ns, "qwen7", metav1.ConditionFalse, v1alpha1.ReasonInsufficientGPUMemory)
	testutil.Eventually(t, timeout, func() bool {
		_, soErr := getUnstructured(env.Client, scaledObjectGVK, "qwen7")
		depErr := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "qwen7"}, &appsv1.Deployment{})
		return apierrors.IsNotFound(depErr) && apierrors.IsNotFound(soErr) && len(env.LiteLLM.Models()) == 0
	})
}

// QueueQuery is the scaling signal: requests waiting for llama.cpp (unchanged,
// existing clusters must not see their ScaledObject change), requests in
// flight (running + waiting) for vLLM, whose waiting gauge stays at 0 until
// the batch is full.
func TestQueueQuery(t *testing.T) {
	md := newMD("qwen", vllmModel)
	md.Namespace = "tenant-acme"
	for _, c := range []struct {
		rt   v1alpha1.Runtime
		want string
	}{
		{v1alpha1.RuntimeLlamaCPP, `sum(llamacpp:requests_deferred{namespace="tenant-acme",pod=~"qwen-.*"})`},
		{v1alpha1.RuntimeVLLM, `sum(vllm:num_requests_running{namespace="tenant-acme",pod=~"qwen-.*"}) + sum(vllm:num_requests_waiting{namespace="tenant-acme",pod=~"qwen-.*"})`},
	} {
		if got := modeldeployment.QueueQuery(md, c.rt); got != c.want {
			t.Errorf("QueueQuery(%s) = %s\nwant %s", c.rt, got, c.want)
		}
	}
}

func vllmPod(name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{
			"app.kubernetes.io/name": "llamacpp", "app.kubernetes.io/instance": "qwen7", "jazo.ai/model": "qwen7",
		}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "vllm", Image: "vllm/vllm-openai:v0.32.0"}}},
	}
}

// Review Focus 3: KEDA asked for more replicas than the GPU holds; one is
// ready, the other waits for scheduling: the model is Running with exactly
// one ready replica, not Pending nor Failed.
func TestVLLMOneReadyOnePendingIsRunning(t *testing.T) {
	env := start(t, withKAI(true))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("qwen7", vllmModel))
	waitMD(t, env.Client, "qwen7", isReady)
	waiting := vllmPod("qwen7-waiting")
	create(t, env.Client, waiting)
	waiting.Status.Phase = corev1.PodPending
	waiting.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable"}}
	if err := env.Client.Status().Update(context.Background(), waiting); err != nil {
		t.Fatal(err)
	}
	var dep appsv1.Deployment
	get(t, env.Client, "qwen7", &dep)
	patch := client.MergeFrom(dep.DeepCopy())
	dep.Status.Replicas, dep.Status.ReadyReplicas, dep.Status.UnavailableReplicas = 2, 1, 1
	if err := env.Client.Status().Patch(context.Background(), &dep, patch); err != nil {
		t.Fatal(err)
	}
	waitMD(t, env.Client, "qwen7", func(md *v1alpha1.ModelDeployment) bool {
		return md.Status.Phase == "Running" && md.Status.ReadyReplicas == 1 && isReady(md)
	})
}

// Review Focus 5: switching an existing ModelDeployment from llama.cpp to
// vLLM and back replaces the workload in place, deletes the cache of the
// former runtime and re-points LiteLLM: the alias keeps its ID, with the new
// provider and address, and no entry is left behind.
func TestRuntimeSwitchReplacesWorkloadAndRegistration(t *testing.T) {
	env := start(t, withKAI(false))
	gpuNode(t, env.Client, "gpu-1", l4MemoryMiB)
	create(t, env.Client, newMD("chat", model, "chat-default"))
	waitMD(t, env.Client, "chat", isReady)
	aliasID := id("chat", "chat-default")

	setModel := func(m string) {
		t.Helper()
		md := mustMD(t, env, "chat")
		patch := client.MergeFrom(md.DeepCopy())
		md.Spec.Model = m
		if err := env.Client.Patch(context.Background(), md, patch); err != nil {
			t.Fatal(err)
		}
	}
	gone := func(name string) func() bool {
		return func() bool {
			var pvc corev1.PersistentVolumeClaim
			err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &pvc)
			return apierrors.IsNotFound(err) || (err == nil && !pvc.DeletionTimestamp.IsZero())
		}
	}
	registered := func(provider, apiBase, upstream string, served string) func() bool {
		return func() bool {
			ms := env.LiteLLM.Models()
			want := map[string]bool{aliasID: true, id("chat", served): true}
			if len(ms) != len(want) {
				return false
			}
			for _, m := range ms {
				if !want[m.ID] || m.Provider != provider || m.APIBase != apiBase || m.Upstream != upstream {
					return false
				}
			}
			return true
		}
	}

	setModel(vllmModel)
	testutil.Eventually(t, timeout, func() bool {
		var dep appsv1.Deployment
		err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "chat"}, &dep)
		return err == nil && len(dep.Spec.Template.Spec.InitContainers) == 0 &&
			len(dep.Spec.Template.Spec.Containers) == 1 && dep.Spec.Template.Spec.Containers[0].Name == "vllm"
	})
	testutil.Eventually(t, timeout, gone("chat-model-cache"))
	testutil.Eventually(t, timeout, registered("hosted_vllm", "http://chat.jazo-models.svc:8000/v1", "chat", vllmModel))
	var pvc corev1.PersistentVolumeClaim
	get(t, env.Client, "chat-hf-cache", &pvc)

	setModel(model)
	testutil.Eventually(t, timeout, func() bool {
		var dep appsv1.Deployment
		err := env.Client.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "chat"}, &dep)
		return err == nil && len(dep.Spec.Template.Spec.InitContainers) == 1 &&
			dep.Spec.Template.Spec.Containers[0].Name == "llama-server" &&
			len(dep.Spec.Template.Spec.Volumes) == 1 && dep.Spec.Template.Spec.NodeSelector == nil
	})
	testutil.Eventually(t, timeout, gone("chat-hf-cache"))
	testutil.Eventually(t, timeout, registered("openai", "http://chat.jazo-models.svc:8080/v1", "", model))
	get(t, env.Client, "chat-model-cache", &pvc)
	if m := env.LiteLLM.Models(); !slices.ContainsFunc(m, func(x litellm.Model) bool { return x.ID == aliasID }) {
		t.Errorf("alias %s lost: %+v", aliasID, m)
	}
}

// The GPU share is validated by the schema: a fraction between 0 and 1 with
// at most two decimals, a non-negative count, never both.
func TestGPUSpecSchema(t *testing.T) {
	env := start(t, withKAI(true))
	for name, c := range map[string]struct {
		gpu  v1alpha1.GPUSpec
		want string
	}{
		"fraction 1":       {v1alpha1.GPUSpec{Fraction: "1"}, "should match"},
		"fraction 0.125":   {v1alpha1.GPUSpec{Fraction: "0.125"}, "should match"},
		"fraction 0.0":     {v1alpha1.GPUSpec{Fraction: "0.0"}, "fraction must be greater than 0"},
		"negative count":   {v1alpha1.GPUSpec{Count: -1}, "greater than or equal to 0"},
		"count + fraction": {v1alpha1.GPUSpec{Count: 1, Fraction: "0.5"}, "count and fraction are mutually exclusive"},
	} {
		md := newMD("bad", vllmModel)
		md.Spec.GPU = c.gpu
		err := env.Client.Create(context.Background(), md)
		if !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want Invalid with %q", name, err, c.want)
		}
	}
	ok := newMD("ok", vllmModel)
	ok.Spec.GPU = v1alpha1.GPUSpec{Fraction: "0.05"}
	create(t, env.Client, ok)
}
