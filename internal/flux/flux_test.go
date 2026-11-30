// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package flux

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/kube"
)

func TestManifestChecksum(t *testing.T) {
	sum := sha256.Sum256(installManifest)
	if got := hex.EncodeToString(sum[:]); got != ManifestSHA256 {
		t.Fatalf("embedded manifest sha256 = %s, want %s", got, ManifestSHA256)
	}
}

func TestBootstrapManifests_golden(t *testing.T) {
	got, err := BootstrapManifests(Source{
		URL:      "oci://k3d-jazo-registry:5000/jazo/platform-core",
		Tag:      "dev",
		Path:     "./clusters/local",
		Insecure: true,
		// A new value on every bootstrap makes source-controller re-resolve the tag at once.
		RequestedAt: "2026-11-08T10:00:00.123456789Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/bootstrap.golden.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("bootstrap manifests differ from golden:\n%s", got)
	}
}

func TestBootstrapManifests_secretRef(t *testing.T) {
	got, err := BootstrapManifests(Source{
		URL:       "oci://rg.fr-par.scw.cloud/jazo-lab/jazo/platform-core",
		Tag:       "v0.1.0",
		Path:      "./clusters/cloud",
		SecretRef: "jazo-registry",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "  insecure: false\n  secretRef:\n    name: jazo-registry\n---"
	if !strings.Contains(string(got), want) {
		t.Fatalf("bootstrap lacks the pull secret reference %q:\n%s", want, got)
	}
}

// --- WaitReady ---

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time        { return f.t }
func (f *fakeClock) sleep(d time.Duration) { f.t = f.t.Add(d) }

func useFakeClock(t *testing.T) *fakeClock {
	t.Helper()
	fc := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	oldNow, oldSleep := now, sleep
	now, sleep = fc.now, func(_ context.Context, d time.Duration) error { fc.sleep(d); return nil }
	t.Cleanup(func() { now, sleep = oldNow, oldSleep })
	return fc
}

func fluxObj(gvr schema.GroupVersionResource, kind, name string, conds ...map[string]any) *unstructured.Unstructured {
	cs := make([]any, 0, len(conds))
	for _, c := range conds {
		cs = append(cs, c)
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvr.GroupVersion().String(),
		"kind":       kind,
		"metadata":   map[string]any{"name": name, "namespace": "flux-system"},
		"status":     map[string]any{"conditions": cs},
	}}
}

func cond(typ, status, reason, msg string) map[string]any {
	return map[string]any{"type": typ, "status": status, "reason": reason, "message": msg}
}

func newClient(objs ...runtime.Object) *kube.Client {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			kustomizationGVR: "KustomizationList",
			helmReleaseGVR:   "HelmReleaseList",
		}, objs...)
	return &kube.Client{Dynamic: dyn}
}

func TestWaitReady_succeeds_whenAllReady(t *testing.T) {
	useFakeClock(t)
	c := newClient(
		fluxObj(kustomizationGVR, "Kustomization", "jazo-root", cond("Ready", "True", "ReconciliationSucceeded", "ok")),
		fluxObj(helmReleaseGVR, "HelmRelease", "cilium", cond("Ready", "True", "InstallSucceeded", "ok")),
	)
	var updates int
	if err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Minute, OnUpdate: func([]Status) { updates++ }}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if updates != 1 {
		t.Errorf("onUpdate called %d times, want 1", updates)
	}
}

func TestWaitReady_stalled_helmrelease_returns_early(t *testing.T) {
	fc := useFakeClock(t)
	start := fc.t
	c := newClient(fluxObj(helmReleaseGVR, "HelmRelease", "broken",
		cond("Ready", "False", "InstallFailed", "boom"),
		cond("Stalled", "True", "RetriesExceeded", "chart not found")))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: 10 * time.Minute})
	if err == nil || !strings.Contains(err.Error(), "chart not found") || !strings.Contains(err.Error(), "HelmRelease/flux-system/broken") {
		t.Fatalf("want stalled error naming resource, got %v", err)
	}
	if elapsed := fc.t.Sub(start); elapsed >= 10*time.Second {
		t.Errorf("simulated elapsed %v, want < 10s", elapsed)
	}
}

func TestWaitReady_surfaces_failing_resource(t *testing.T) {
	fc := useFakeClock(t)
	start := fc.t
	c := newClient(fluxObj(kustomizationGVR, "Kustomization", "apps",
		cond("Ready", "False", "BuildFailed", "kustomize build failed")))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: 10 * time.Minute})
	if err == nil || !strings.Contains(err.Error(), "BuildFailed") || !strings.Contains(err.Error(), "apps") {
		t.Fatalf("want error with reason and name, got %v", err)
	}
	if elapsed := fc.t.Sub(start); elapsed < 60*time.Second || elapsed > 2*time.Minute {
		t.Errorf("failed after %v, want just over 60s", elapsed)
	}
}

func TestWaitReady_progressingDoesNotFailEarly_butTimesOut(t *testing.T) {
	useFakeClock(t)
	c := newClient(fluxObj(kustomizationGVR, "Kustomization", "slow",
		cond("Ready", "False", "Progressing", "reconciling")))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: 3 * time.Minute})
	if err == nil || !strings.Contains(err.Error(), "Kustomization/flux-system/slow") || !strings.Contains(err.Error(), "Progressing") {
		t.Fatalf("want timeout error listing slow, got %v", err)
	}
}

// A HelmRelease whose chart is not fetched yet (new HelmRepository, or
// helm-controller busy with the other releases) reports SourceNotReady for
// over a minute on a first install (J3a e2e): it is waited for during
// sourceGrace, not failed after failureGrace.
func TestWaitReady_sourceNotReadyIsTransient(t *testing.T) {
	fc := useFakeClock(t)
	start := fc.t
	c := newClient(fluxObj(helmReleaseGVR, "HelmRelease", "jazo-audit-collector",
		cond("Ready", "False", "SourceNotReady", "HelmChart 'flux-system/x' is not ready: latest generation of object has not been reconciled")))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: 4 * time.Minute})
	if err == nil || strings.Contains(err.Error(), "en échec") || !strings.Contains(err.Error(), "SourceNotReady") {
		t.Fatalf("want a timeout listing the release, not an early failure; got %v", err)
	}
	if elapsed := fc.t.Sub(start); elapsed < 4*time.Minute {
		t.Errorf("gave up after %v, before the 4-minute timeout", elapsed)
	}
}

// A source that never becomes ready (wrong chart name or version,
// unreachable repository) fails after sourceGrace, well before the timeout,
// with the release, the reason and the message.
func TestWaitReady_sourceNotReadyFailsAfterGrace(t *testing.T) {
	fc := useFakeClock(t)
	start := fc.t
	c := newClient(fluxObj(helmReleaseGVR, "HelmRelease", "loki",
		cond("Ready", "False", "SourceNotReady", "chart \"loki\" version \"99.0.0\" not found")))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: 20 * time.Minute})
	if err == nil || !strings.Contains(err.Error(), "HelmRelease/flux-system/loki en échec (SourceNotReady)") || !strings.Contains(err.Error(), "99.0.0") {
		t.Fatalf("want a failure naming the release, reason and message; got %v", err)
	}
	if elapsed := fc.t.Sub(start); elapsed < sourceGrace || elapsed > sourceGrace+time.Minute {
		t.Errorf("failed after %v, want just over %v", elapsed, sourceGrace)
	}
}

func TestWaitReady_noObjectsKeepsWaiting(t *testing.T) {
	useFakeClock(t)
	err := WaitReady(context.Background(), newClient(), WaitOptions{Timeout: time.Minute})
	if err == nil {
		t.Fatal("want timeout error")
	}
}

func withRevision(o *unstructured.Unstructured, rev string) *unstructured.Unstructured {
	_ = unstructured.SetNestedField(o.Object, rev, "status", "lastAppliedRevision")
	return o
}

func TestWaitReady_waitsForExpectedRevision(t *testing.T) {
	useFakeClock(t)
	ready := cond("Ready", "True", "ReconciliationSucceeded", "ok")
	c := newClient(
		withRevision(fluxObj(kustomizationGVR, "Kustomization", "jazo-root", ready), "dev-2@sha256:bbb"),
		withRevision(fluxObj(kustomizationGVR, "Kustomization", "models", ready), "dev-1@sha256:aaa"),
		fluxObj(helmReleaseGVR, "HelmRelease", "litellm", cond("Ready", "True", "UpgradeSucceeded", "ok")),
	)
	gvr := kustomizationGVR
	polls := 0
	var pendingSeen, updatedSeen bool
	err := WaitReady(context.Background(), c, WaitOptions{
		Timeout:  10 * time.Minute,
		Revision: "dev-2",
		OnUpdate: func(st []Status) {
			for _, s := range st {
				if s.Name == "models" {
					pendingSeen = pendingSeen || !s.AtRevision("dev-2")
					updatedSeen = updatedSeen || s.AtRevision("dev-2")
				}
			}
		},
		OnPoll: func([]Status) error {
			polls++
			if polls == 3 { // Flux applies the new revision after a few polls
				o, err := c.Dynamic.Resource(gvr).Namespace("flux-system").Get(context.Background(), "models", metav1.GetOptions{})
				if err != nil {
					return err
				}
				withRevision(o, "dev-2@sha256:ccc")
				if _, err := c.Dynamic.Resource(gvr).Namespace("flux-system").Update(context.Background(), o, metav1.UpdateOptions{}); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if polls < 4 {
		t.Errorf("WaitReady returned after %d polls although models was on an old revision", polls)
	}
	if !pendingSeen || !updatedSeen {
		t.Errorf("updates: pending=%v updated=%v, want both", pendingSeen, updatedSeen)
	}
}

func TestWaitReady_oldRevisionTimesOut(t *testing.T) {
	useFakeClock(t)
	c := newClient(withRevision(fluxObj(kustomizationGVR, "Kustomization", "models",
		cond("Ready", "True", "ReconciliationSucceeded", "ok")), "dev-1@sha256:aaa"))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Minute, Revision: "dev-2"})
	if err == nil || !strings.Contains(err.Error(), "dev-1@sha256:aaa") || !strings.Contains(err.Error(), "dev-2") {
		t.Fatalf("want timeout naming both revisions, got %v", err)
	}
}

func TestWaitReady_retriesAfterListError(t *testing.T) {
	useFakeClock(t)
	c := newClient(fluxObj(kustomizationGVR, "Kustomization", "jazo-root", cond("Ready", "True", "ReconciliationSucceeded", "ok")))
	fails := 1
	c.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		if fails > 0 {
			fails--
			return true, nil, errors.New("connection refused")
		}
		return false, nil, nil
	})
	var listErrs []error
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Minute, OnListError: func(e error) { listErrs = append(listErrs, e) }})
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if len(listErrs) != 1 || !strings.Contains(listErrs[0].Error(), "connection refused") {
		t.Errorf("list errors reported: %v", listErrs)
	}
}

func TestWaitReady_persistentListErrorTimesOutWithLastError(t *testing.T) {
	useFakeClock(t)
	c := newClient()
	c.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Minute})
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("want last list error, got %v", err)
	}
}

func TestWaitReady_onPollErrorStops(t *testing.T) {
	useFakeClock(t)
	c := newClient(fluxObj(kustomizationGVR, "Kustomization", "models", cond("Ready", "False", "Progressing", "")))
	want := errors.New("init failed")
	if err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Hour, OnPoll: func([]Status) error { return want }}); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestListStatuses_readsLastAppliedRevision(t *testing.T) {
	c := newClient(withRevision(fluxObj(kustomizationGVR, "Kustomization", "models"), "v0.1.0@sha256:abc"))
	got, err := ListStatuses(context.Background(), c)
	if err != nil || len(got) != 1 || got[0].Revision != "v0.1.0@sha256:abc" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if !got[0].AtRevision("v0.1.0") || got[0].AtRevision("v0.1") || !got[0].AtRevision("") {
		t.Errorf("AtRevision mismatch for %q", got[0].Revision)
	}
}

func TestBootstrapManifests_noRequestedAtOmitsAnnotation(t *testing.T) {
	got, err := BootstrapManifests(Source{URL: "oci://r/p", Tag: "dev", Path: "./clusters/local"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "annotations") || strings.Contains(string(got), "requestedAt") {
		t.Fatalf("annotation rendered without a timestamp:\n%s", got)
	}
}

// jazo-root substitutes the cluster variables in clusters/<profile>: the cloud
// infra-configs path names the TLS mode (${JAZO_TLS_MODE}).
func TestBootstrapManifests_rootSubstitutesClusterVars(t *testing.T) {
	got, err := BootstrapManifests(Source{URL: "oci://r/p", Tag: "dev", Path: "./clusters/cloud"})
	if err != nil {
		t.Fatal(err)
	}
	docs := strings.Split(string(got), "\n---\n")
	var root map[string]any
	for _, d := range docs {
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(d), &obj); err != nil {
			t.Fatal(err)
		}
		if obj["kind"] == "Kustomization" {
			root = obj
		}
	}
	spec, _ := root["spec"].(map[string]any)
	pb, _ := spec["postBuild"].(map[string]any)
	from, _ := pb["substituteFrom"].([]any)
	if len(from) != 1 {
		t.Fatalf("jazo-root postBuild.substituteFrom = %v, want the ConfigMap jazo-cluster-vars", from)
	}
	ref, _ := from[0].(map[string]any)
	if ref["kind"] != "ConfigMap" || ref["name"] != "jazo-cluster-vars" || ref["optional"] == true {
		t.Errorf("jazo-root substituteFrom %v, want required ConfigMap jazo-cluster-vars", ref)
	}
}

func TestAtRevision_tagOrFullRevision(t *testing.T) {
	s := Status{Kind: "Kustomization", Revision: "v0.1.0@sha256:abc"}
	for rev, want := range map[string]bool{
		"":                  true,
		"v0.1.0":            true,  // tag only: prefix match
		"v0.1":              false, // not the same tag
		"v0.1.0@sha256:abc": true,  // full revision: exact match
		"v0.1.0@sha256:def": false, // same tag, other content
		"v0.1.0@sha256:ab":  false, // no prefix match on the digest
		"v0.2.0@sha256:abc": false,
	} {
		if got := s.AtRevision(rev); got != want {
			t.Errorf("AtRevision(%q) on %q = %v, want %v", rev, s.Revision, got, want)
		}
	}
	if !(Status{Kind: "HelmRelease", Revision: "x"}).AtRevision("v0.1.0@sha256:abc") {
		t.Error("a HelmRelease carries no artifact revision and always matches")
	}
}

// Same tag, new digest (a CI build re-pushes its commit tag): the wait must
// not return while a Kustomization still shows the old digest.
func TestWaitReady_sameTagNewDigestWaitsForDigest(t *testing.T) {
	useFakeClock(t)
	ready := cond("Ready", "True", "ReconciliationSucceeded", "ok")
	c := newClient(withRevision(fluxObj(kustomizationGVR, "Kustomization", "jazo-root", ready), "abc123@sha256:old"))
	gvr := kustomizationGVR
	polls := 0
	err := WaitReady(context.Background(), c, WaitOptions{
		Timeout:  10 * time.Minute,
		Revision: "abc123@sha256:new",
		OnPoll: func([]Status) error {
			polls++
			if polls == 3 {
				o, err := c.Dynamic.Resource(gvr).Namespace("flux-system").Get(context.Background(), "jazo-root", metav1.GetOptions{})
				if err != nil {
					return err
				}
				withRevision(o, "abc123@sha256:new")
				_, err = c.Dynamic.Resource(gvr).Namespace("flux-system").Update(context.Background(), o, metav1.UpdateOptions{})
				return err
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if polls < 4 {
		t.Errorf("WaitReady returned after %d polls although jazo-root was on the old digest", polls)
	}
}

func TestWaitReady_oldDigestTimesOutNamingBothRevisions(t *testing.T) {
	useFakeClock(t)
	c := newClient(withRevision(fluxObj(kustomizationGVR, "Kustomization", "jazo-root",
		cond("Ready", "True", "ReconciliationSucceeded", "ok")), "abc123@sha256:old"))
	err := WaitReady(context.Background(), c, WaitOptions{Timeout: time.Minute, Revision: "abc123@sha256:new"})
	if err == nil || !strings.Contains(err.Error(), `révision "abc123@sha256:old" appliquée, abc123@sha256:new attendue`) {
		t.Fatalf("want timeout naming both revisions, got %v", err)
	}
}

func TestListStatuses_noReadyConditionIsUnknown(t *testing.T) {
	c := newClient(fluxObj(helmReleaseGVR, "HelmRelease", "new"))
	got, err := ListStatuses(context.Background(), c)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Ready || got[0].Reason != "Unknown" {
		t.Errorf("unexpected status %+v", got[0])
	}
}

// --- Install ---

func TestInstall_appliesManifestAndWaits(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	var patched int
	dyn.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pa, ok := action.(k8stesting.PatchAction)
		if !ok || pa.GetPatchType() != types.ApplyPatchType {
			return false, nil, nil
		}
		obj := &unstructured.Unstructured{}
		if err := json.Unmarshal(pa.GetPatch(), &obj.Object); err != nil {
			return true, nil, err
		}
		if obj.GetKind() == "CustomResourceDefinition" {
			_ = unstructured.SetNestedSlice(obj.Object, []any{cond("Established", "True", "", "")}, "status", "conditions")
		}
		patched++
		gvr, ns := pa.GetResource(), pa.GetNamespace()
		tr := dyn.Tracker()
		if _, err := tr.Get(gvr, ns, pa.GetName()); err == nil {
			return true, obj, tr.Update(gvr, obj, ns)
		}
		return true, obj, tr.Create(gvr, obj, ns)
	})

	m := meta.NewDefaultRESTMapper(nil)
	objs, err := decodeAll(installManifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		scope := meta.RESTScopeNamespace
		switch o.GetKind() {
		case "Namespace", "CustomResourceDefinition", "ClusterRole", "ClusterRoleBinding":
			scope = meta.RESTScopeRoot
		}
		m.Add(o.GroupVersionKind(), scope)
	}

	typed := kubefake.NewSimpleClientset(
		deploy("source-controller"), deploy("kustomize-controller"),
		deploy("helm-controller"), deploy("notification-controller"))
	c := &kube.Client{Dynamic: dyn, Typed: typed, Mapper: m}

	var out strings.Builder
	if err := Install(context.Background(), c, &out); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if patched < 10 {
		t.Errorf("only %d objects applied", patched)
	}
	if !strings.Contains(out.String(), "Installation de Flux "+Version) || !strings.Contains(out.String(), "Flux prêt") {
		t.Errorf("unexpected progress output: %q", out.String())
	}
}

func deploy(name string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "flux-system"},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions:    []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}},
		},
	}
}

func decodeAll(data []byte) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	for _, doc := range strings.Split(string(data), "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		o := &unstructured.Unstructured{}
		if err := yaml.Unmarshal([]byte(doc), &o.Object); err != nil {
			return nil, err
		}
		if o.Object != nil {
			out = append(out, o)
		}
	}
	return out, nil
}

// A version made only of digits (a short Git SHA such as 6585529) must stay
// a string: unquoted, YAML reads it as an integer and the API server refuses
// the OCIRepository (".spec.ref.tag: expected string"), seen on the first
// cloud install.
func TestBootstrapManifests_numericTagStaysString(t *testing.T) {
	got, err := BootstrapManifests(Source{URL: "oci://r/p", Tag: "6585529", Path: "./clusters/cloud", SecretRef: "jazo-registry"})
	if err != nil {
		t.Fatal(err)
	}
	var repo map[string]any
	if err := yaml.Unmarshal([]byte(strings.Split(string(got), "\n---\n")[0]), &repo); err != nil {
		t.Fatal(err)
	}
	spec, _ := repo["spec"].(map[string]any)
	ref, _ := spec["ref"].(map[string]any)
	if tag, ok := ref["tag"].(string); !ok || tag != "6585529" {
		t.Errorf("spec.ref.tag = %#v (%T), want the string \"6585529\"", ref["tag"], ref["tag"])
	}
}

// --- WaitReady: a Kustomization seen ready at the expected revision stays ready ---

// replaceObj replaces the Flux object of the same name with obj, as a controller
// updating its status does between two polls.
func replaceObj(t *testing.T, c *kube.Client, gvr schema.GroupVersionResource, obj *unstructured.Unstructured) error {
	t.Helper()
	_, err := c.Dynamic.Resource(gvr).Namespace("flux-system").Update(context.Background(), obj, metav1.UpdateOptions{})
	return err
}

// waitAfterFirstPoll runs WaitReady and applies change once, after the first poll.
func waitAfterFirstPoll(c *kube.Client, o WaitOptions, change func() error) error {
	polls := 0
	o.OnPoll = func([]Status) error {
		polls++
		if polls == 1 {
			return change()
		}
		return nil
	}
	return WaitReady(context.Background(), c, o)
}

const revAAA = "v1@sha256:aaa"

func readyKustomization(name, rev string) *unstructured.Unstructured {
	return withRevision(fluxObj(kustomizationGVR, "Kustomization", name, cond("Ready", "True", "ReconciliationSucceeded", "ok")), rev)
}

func notReady(name, status, reason, rev string) *unstructured.Unstructured {
	o := fluxObj(kustomizationGVR, "Kustomization", name, cond("Ready", status, reason, "msg"))
	if rev != "" {
		withRevision(o, rev)
	}
	return o
}

func TestWaitReady_readyKustomizationSurvivesIntervalReconcile(t *testing.T) {
	fc := useFakeClock(t)
	start := fc.now()
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second, Revision: revAAA}, func() error {
		if err := replaceObj(t, c, kustomizationGVR, notReady("a", "Unknown", "Progressing", revAAA)); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if d := fc.now().Sub(start); d >= 15*time.Second {
		t.Errorf("took %s simulated, want < 15s", d)
	}
}

func TestWaitReady_readyKustomizationSurvivesDependencyNotReady(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second, Revision: revAAA}, func() error {
		if err := replaceObj(t, c, kustomizationGVR, notReady("a", "False", "DependencyNotReady", revAAA)); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
}

func TestWaitReady_neverReadyAtRevisionIsNotRemembered(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", "v1@sha256:bbb"), readyKustomization("b", revAAA))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second, Revision: revAAA}, func() error {
		return replaceObj(t, c, kustomizationGVR, notReady("a", "Unknown", "Progressing", "v1@sha256:bbb"))
	})
	if err == nil || !strings.Contains(err.Error(), "Kustomization/flux-system/a") {
		t.Fatalf("want timeout naming a, got %v", err)
	}
}

func TestWaitReady_rememberedKustomizationForgottenOnNewRevision(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second, Revision: "v1"}, func() error {
		if err := replaceObj(t, c, kustomizationGVR, notReady("a", "Unknown", "Progressing", "v1@sha256:bbb")); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err == nil || !strings.Contains(err.Error(), "délai") {
		t.Fatalf("want timeout, got %v", err)
	}
}

func TestWaitReady_rememberedKustomizationFailingIsNotReady(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 10 * time.Minute, Revision: revAAA}, func() error {
		if err := replaceObj(t, c, kustomizationGVR, notReady("a", "False", "HealthCheckFailed", revAAA)); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err == nil || !strings.Contains(err.Error(), "en échec (HealthCheckFailed)") {
		t.Fatalf("want failure HealthCheckFailed, got %v", err)
	}
}

func TestWaitReady_rememberedKustomizationStalledFails(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 10 * time.Minute, Revision: revAAA}, func() error {
		o := fluxObj(kustomizationGVR, "Kustomization", "a",
			cond("Ready", "Unknown", "Progressing", "msg"), cond("Stalled", "True", "Stalled", "stuck"))
		if err := replaceObj(t, c, kustomizationGVR, withRevision(o, revAAA)); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err == nil || !strings.Contains(err.Error(), "bloqué") {
		t.Fatalf("want stalled error, got %v", err)
	}
}

func TestWaitReady_helmReleaseIsNeverRemembered(t *testing.T) {
	useFakeClock(t)
	c := newClient(
		fluxObj(helmReleaseGVR, "HelmRelease", "h", cond("Ready", "True", "UpgradeSucceeded", "ok")),
		notReady("b", "False", "Progressing", ""),
	)
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second, Revision: revAAA}, func() error {
		if err := replaceObj(t, c, helmReleaseGVR, fluxObj(helmReleaseGVR, "HelmRelease", "h", cond("Ready", "Unknown", "Progressing", "msg"))); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err == nil || !strings.Contains(err.Error(), "HelmRelease/flux-system/h") {
		t.Fatalf("want timeout naming h, got %v", err)
	}
}

func TestWaitReady_noRevisionNoMemory(t *testing.T) {
	useFakeClock(t)
	c := newClient(readyKustomization("a", revAAA), notReady("b", "False", "Progressing", ""))
	err := waitAfterFirstPoll(c, WaitOptions{Timeout: 15 * time.Second}, func() error {
		if err := replaceObj(t, c, kustomizationGVR, notReady("a", "Unknown", "Progressing", revAAA)); err != nil {
			return err
		}
		return replaceObj(t, c, kustomizationGVR, readyKustomization("b", revAAA))
	})
	if err == nil || !strings.Contains(err.Error(), "Kustomization/flux-system/a") {
		t.Fatalf("want timeout naming a, got %v", err)
	}
}
