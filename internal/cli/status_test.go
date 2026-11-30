// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/product"
)

// fakeKube makes `jazo status` read Flux objects from an empty fake cluster:
// no GPU node, no KAI.
func fakeKube(t *testing.T) { t.Helper(); fakeKubeGPU(t, nil, nil) }

// fakeKubeGPU is fakeKube with typed objects (nodes, pods) and KAI queues;
// a nil queues slice means the cluster does not serve the Queue API.
func fakeKubeGPU(t *testing.T, typed []runtime.Object, queues []*unstructured.Unstructured) {
	t.Helper()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}: "KustomizationList",
		{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}:        "HelmReleaseList",
		kaiQueuesGVR: "QueueList",
	})
	if queues == nil {
		dyn.PrependReactor("list", "queues", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(kaiQueuesGVR.GroupResource(), "")
		})
	}
	for _, q := range queues {
		if _, err := dyn.Resource(kaiQueuesGVR).Create(context.Background(), q, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	prev := newKubeClient
	newKubeClient = func(string) (*kube.Client, error) {
		return &kube.Client{Dynamic: dyn, Typed: kubefake.NewSimpleClientset(typed...)}, nil
	}
	t.Cleanup(func() { newKubeClient = prev })
}

func gpuNode(name, gpus string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse(gpus)}}}
}

func gpuPod(name, node, gpus string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tenant-a"},
		Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "c", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse(gpus)}}}}},
		Status: corev1.PodStatus{Phase: phase}}
}

func kaiQueueObj(name, parent string, quota any, allocated map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "scheduling.run.ai/v2", "kind": "Queue",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"parentQueue": parent, "resources": map[string]any{"gpu": map[string]any{"quota": quota}}},
	}}
	if parent == "" {
		delete(u.Object["spec"].(map[string]any), "parentQueue")
	}
	if allocated != nil {
		u.Object["status"] = map[string]any{"allocated": allocated}
	}
	return u
}

func TestStatus_gpuSection(t *testing.T) {
	waiting := modelDeployment("tenant-a", "chat-a", "Pending", 0, 1, 0)
	waiting.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse,
		Reason: v1alpha1.ReasonNoGPUNode, Message: "aucun nœud GPU : le modèle démarrera à l'arrivée d'un nœud GPU", LastTransitionTime: metav1.Now()}}
	cases := map[string]struct {
		typed   []runtime.Object
		queues  []*unstructured.Unstructured
		mds     []client.Object
		want    []string
		notWant []string
	}{
		"no GPU node, no KAI (local profile)": {
			want: []string{"GPU : — (aucun nœud GPU)\nFiles KAI : —\n"},
		},
		"GPU node, no KAI: whole GPUs from pod requests": {
			typed: []runtime.Object{gpuNode("gpu-1", "2"), gpuPod("a", "gpu-1", "1", corev1.PodRunning),
				gpuPod("done", "gpu-1", "1", corev1.PodSucceeded), gpuPod("elsewhere", "cpu-1", "1", corev1.PodRunning)},
			want: []string{"GPU : 1 nœud(s) GPU, 1/2 GPU alloués\nFiles KAI : —\n"},
		},
		"KAI with tenant queues": {
			typed: []runtime.Object{gpuNode("gpu-1", "1")},
			queues: []*unstructured.Unstructured{
				kaiQueueObj("jazo", "", int64(-1), map[string]any{"nvidia.com/gpu": "1"}),
				kaiQueueObj("equipe-b", "jazo", 0.5, nil),
				kaiQueueObj("equipe-a", "jazo", 0.5, map[string]any{"nvidia.com/gpu": "500m", "cpu": "1000"}),
			},
			want: []string{"GPU : 1 nœud(s) GPU, 0.5/1 GPU alloués\nFiles KAI\n",
				"FILE      QUOTA GPU  USAGE GPU\nequipe-a  0.5        0.5\nequipe-b  0.5        0\n"},
			notWant: []string{"\njazo  "},
		},
		"only the queues under the root queue, with their real name": {
			typed: []runtime.Object{gpuNode("gpu-1", "1")},
			queues: []*unstructured.Unstructured{
				kaiQueueObj("jazo", "", int64(-1), nil),
				kaiQueueObj("tenant-equipe-a", "jazo", 0.5, map[string]any{"nvidia.com/gpu": "500m"}),
				kaiQueueObj("default-parent-queue", "", int64(-1), nil),
				kaiQueueObj("default-queue", "default-parent-queue", int64(-1), nil),
			},
			want:    []string{"FILE             QUOTA GPU  USAGE GPU\ntenant-equipe-a  0.5        0.5\n"},
			notWant: []string{"default-queue", "default-parent-queue"},
		},
		"KAI without tenant queue": {
			typed:  []runtime.Object{gpuNode("gpu-1", "1")},
			queues: []*unstructured.Unstructured{kaiQueueObj("jazo", "", int64(-1), nil)},
			want:   []string{"GPU : 1 nœud(s) GPU, 0/1 GPU alloués\nFiles KAI : aucune file de locataire\n"},
		},
		"model waiting for a GPU node shows its reason": {
			mds: []client.Object{waiting},
			want: []string{"GPU : — (aucun nœud GPU)\n",
				"\nModèles en attente d'un GPU\n  tenant-a/chat-a : Pending (NoGPUNode : aucun nœud GPU : le modèle démarrera à l'arrivée d'un nœud GPU)\n"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tc.mds...)
			fakeKubeGPU(t, tc.typed, tc.queues)
			out := h.ok("status")
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("stdout lacks %q:\n%s", w, out)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(out, w) {
					t.Errorf("stdout contains %q:\n%s", w, out)
				}
			}
		})
	}
}

func TestStatus_showsTenantsAndModels(t *testing.T) {
	blocked := metav1.Condition{Type: v1alpha1.ConditionQuotaExceeded, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonQuotaExceeded, LastTransitionTime: metav1.Now()}
	h := newHarness(t,
		tenant("default", "Locataire par défaut", 0, 10, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled)),
		tenant("acme", "Acme", 1000, 1000, readyCond(metav1.ConditionTrue, v1alpha1.ReasonReconciled), blocked),
		modelDeployment("jazo-models", "qwen2-5-0-5b", "Running", 1, 1, 1),
	)
	fakeKube(t)
	out := h.ok("status")

	if !strings.HasPrefix(out, "Cluster jazo (profil , platform-core )\n") || !strings.Contains(out, "TYPE  ESPACE  NOM  PRÊT  RAISON\n") ||
		!strings.Contains(out, "\nModèles : indisponibles (") {
		t.Errorf("the existing output must be kept:\n%s", out)
	}
	tr := func(a, b, c, d, e string) string { return fmt.Sprintf("%-9s%-6s%-10s%-7s%s\n", a, b, c, d, e) }
	tenants := "\nLocataires\n" +
		tr("NOM", "PRÊT", "QUOTA", "USAGE", "BLOQUÉ") +
		tr("acme", "oui", "1000", "1000", "bloqué (quota atteint)") +
		tr("default", "oui", "illimité", "10", "non")
	mr := func(a, b, c, d, e, f string) string {
		return fmt.Sprintf("%-14s%-13s%-9s%-10s%-14s%s\n", a, b, c, d, e, f)
	}
	models := "\nModèles déployés\n" +
		mr("NOM", "ESPACE", "PHASE", "RÉPLICAS", "ALIAS", "CONFLIT") +
		mr("qwen2-5-0-5b", "jazo-models", "Running", "1/1", "chat-default", "non")
	if !strings.HasSuffix(out, tenants+models) {
		t.Errorf("stdout =\n%s\nwant the suffix\n%s", out, tenants+models)
	}
}

func TestStatus_productUnavailable(t *testing.T) {
	newHarness(t)
	fakeKube(t)
	prev := newProductClient
	newProductClient = func(string) (*product.Client, error) { return nil, fmt.Errorf("no CRDs") }
	t.Cleanup(func() { newProductClient = prev })

	var h harness
	h.t = t
	out := h.ok("status")
	if !strings.HasSuffix(out, "\nLocataires et modèles déployés : indisponibles (no CRDs)\n") {
		t.Errorf("stdout =\n%s", out)
	}
}

func TestStatus_clusterFlagAndDeprecatedName(t *testing.T) {
	h := newHarness(t)
	fakeKube(t)
	if out := h.ok("status", "--cluster", "prod"); !strings.HasPrefix(out, "Cluster prod ") || h.kubeconfig != "/prod/kubeconfig" {
		t.Errorf("--cluster prod: kubeconfig = %q, stdout =\n%s", h.kubeconfig, out)
	}
	out, errOut, err := h.run("", "status", "--name", "prod")
	if err != nil || !strings.HasPrefix(out, "Cluster prod ") || errOut != "Avertissement : --name est obsolète, utilisez --cluster\n" {
		t.Errorf("deprecated --name: err = %v, stderr = %q, stdout =\n%s", err, errOut, out)
	}
	_, errOut = h.fails("status", "--name", "prod", "--cluster", "jazo")
	if !strings.HasSuffix(errOut, "Erreur : --name (obsolète) et --cluster ne peuvent pas être utilisés ensemble : utilisez --cluster\n") {
		t.Errorf("both flags: stderr = %q", errOut)
	}
}

func TestStatus_kaiQueuesForbiddenKeepsTheGPULine(t *testing.T) {
	h := newHarness(t)
	fakeKubeGPU(t, []runtime.Object{gpuNode("gpu-1", "1")}, []*unstructured.Unstructured{})
	prev := newKubeClient
	kc, _ := prev("")
	kc.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "queues", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(kaiQueuesGVR.GroupResource(), "", fmt.Errorf("no access"))
	})
	out := h.ok("status")
	if !strings.Contains(out, "GPU : 1 nœud(s) GPU, 0/1 GPU alloués\nFiles KAI : indisponibles (lecture des files KAI : ") || strings.Contains(out, "GPU : indisponible") {
		t.Errorf("stdout =\n%s", out)
	}
}

func TestFluxReady(t *testing.T) {
	cases := map[string]struct {
		st   flux.Status
		want string
	}{
		"ready":                    {flux.Status{Ready: true, Reason: "ReconciliationSucceeded"}, "oui"},
		"its own pass is running":  {flux.Status{Reason: "Progressing"}, "en cours"},
		"waits for a dependency":   {flux.Status{Reason: "DependencyNotReady"}, "en cours"},
		"no condition yet":         {flux.Status{Reason: "Unknown"}, "en cours"},
		"failed":                   {flux.Status{Reason: "BuildFailed"}, "non"},
		"helm install failed":      {flux.Status{Reason: "InstallFailed"}, "non"},
		"stalled while in a cycle": {flux.Status{Reason: "Progressing", Stalled: true}, "non"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := fluxReady(tc.st); got != tc.want {
				t.Errorf("fluxReady(%+v) = %q, want %q", tc.st, got, tc.want)
			}
		})
	}
}
