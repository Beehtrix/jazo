// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"jazo.ai/platform/internal/config"
)

// fakeCloud is a healthy Kapsule cluster, DNS and registry; tests break one part.
type fakeCloud struct {
	cs         *kubefake.Clientset
	newKubeErr error
	allowed    bool
	ips        []string
	dnsErr     error
	// consoleIPs and consoleErr override the answer for console.<domain>.
	consoleIPs []string
	consoleErr error
	pingErr    error
	pinged     string
	auth       authn.Authenticator
}

func newFakeCloud(gitVersion string) *fakeCloud {
	cs := kubefake.NewSimpleClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "scw-jazo-lab-cpu-1"},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
		},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "sbs-default",
			Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}},
	)
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: gitVersion}
	f := &fakeCloud{cs: cs, allowed: true, ips: []string{"51.159.1.2"}}
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authzv1.SelfSubjectAccessReview)
		ra := r.Spec.ResourceAttributes
		if ra == nil || ra.Verb != "*" || ra.Resource != "*" || ra.Group != "*" {
			return true, nil, errors.New("unexpected review")
		}
		r.Status.Allowed = f.allowed
		return true, r, nil
	})
	return f
}

func (f *fakeCloud) env() CloudEnv {
	return CloudEnv{
		NewKube: func(string) (kubernetes.Interface, error) {
			if f.newKubeErr != nil {
				return nil, f.newKubeErr
			}
			return f.cs, nil
		},
		LookupHost: func(_ context.Context, host string) ([]string, error) {
			if host != "api.lab.jazo-groupe.fr" && host != "console.lab.jazo-groupe.fr" {
				return nil, errors.New("unexpected host " + host)
			}
			if host == "console.lab.jazo-groupe.fr" && (f.consoleIPs != nil || f.consoleErr != nil) {
				return f.consoleIPs, f.consoleErr
			}
			return f.ips, f.dnsErr
		},
		PingRegistry: func(_ context.Context, repo string, auth authn.Authenticator) error {
			f.pinged, f.auth = repo, auth
			return f.pingErr
		},
	}
}

func cloudCfg(t *testing.T) *config.Config {
	t.Helper()
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte("apiVersion: v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := config.Default(config.ProfileCloud)
	c.Kubeconfig, c.Domain, c.LoadBalancerIP = kc, "lab.jazo-groupe.fr", "51.159.1.2"
	c.Registry.Host, c.Registry.Namespace = "rg.fr-par.scw.cloud", "jazo-lab"
	c.TLS.ACMEEmail = "admin@jazo-groupe.fr"
	t.Setenv("SCW_SECRET_KEY", "s3cret")
	return c
}

func runCloud(t *testing.T, cfg *config.Config, f *fakeCloud) (map[string]Result, bool) {
	t.Helper()
	results, ok := RunAll(context.Background(), CloudChecks(cfg, f.env()))
	byName := map[string]Result{}
	for _, r := range results {
		byName[r.Name] = r
		if strings.Contains(r.Message+r.Fix, "s3cret") {
			t.Errorf("%s leaks the registry password: %+v", r.Name, r)
		}
	}
	return byName, ok
}

func TestCloudChecks_allPass(t *testing.T) {
	f := newFakeCloud("v1.37.1")
	res, ok := runCloud(t, cloudCfg(t), f)
	if !ok {
		t.Fatalf("checks failed: %+v", res)
	}
	for _, n := range []string{"kubeconfig", "k8s-version", "nodes", "storage-class", "cluster-admin", "dns", "registry"} {
		if !res[n].OK {
			t.Errorf("%s missing or failed: %+v", n, res[n])
		}
	}
	if _, ok := res["dns-credentials"]; ok {
		t.Error("dns-credentials checked in http01")
	}
	if f.pinged != "rg.fr-par.scw.cloud/jazo-lab/jazo/platform-core" {
		t.Errorf("pinged %q", f.pinged)
	}
	b, ok := f.auth.(*authn.Basic)
	if !ok || b.Username != "nologin" || b.Password != "s3cret" {
		t.Errorf("registry auth = %#v", f.auth)
	}
	if !strings.Contains(res["storage-class"].Message, "sbs-default") {
		t.Errorf("storage-class = %+v", res["storage-class"])
	}
}

func TestCloudChecks_failures(t *testing.T) {
	cases := map[string]struct {
		check  string
		want   string
		mutate func(*testing.T, *config.Config, *fakeCloud)
	}{
		"old kubernetes": {"k8s-version", "1.35", func(_ *testing.T, _ *config.Config, f *fakeCloud) {
			f.cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.34.2"}
		}},
		"no ready node": {"nodes", "Ready", func(t *testing.T, _ *config.Config, f *fakeCloud) {
			if err := f.cs.CoreV1().Nodes().Delete(context.Background(), "scw-jazo-lab-cpu-1", metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}},
		"no default storage class": {"storage-class", "par défaut", func(t *testing.T, _ *config.Config, f *fakeCloud) {
			if err := f.cs.StorageV1().StorageClasses().Delete(context.Background(), "sbs-default", metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}},
		"not cluster admin":         {"cluster-admin", "droits", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.allowed = false }},
		"dns elsewhere":             {"dns", "51.159.1.2", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.ips = []string{"1.2.3.4"} }},
		"dns wrong and right":       {"dns", "se résout aussi en 1.2.3.4", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.ips = []string{"1.2.3.4", "51.159.1.2"} }},
		"dns AAAA elsewhere":        {"dns", "2001:db8::1", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.ips = []string{"51.159.1.2", "2001:db8::1"} }},
		"dns unresolved":            {"dns", "api.lab.jazo-groupe.fr", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.dnsErr = errors.New("no such host") }},
		"console elsewhere":         {"dns", "console.lab.jazo-groupe.fr se résout en 1.2.3.4", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.consoleIPs = []string{"1.2.3.4"} }},
		"console unresolved":        {"dns", "console.lab.jazo-groupe.fr ne se résout pas", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.consoleErr = errors.New("no such host") }},
		"registry refused":          {"registry", "rg.fr-par.scw.cloud", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.pingErr = errors.New("HTTP 401") }},
		"registry password missing": {"registry", "SCW_SECRET_KEY", func(t *testing.T, _ *config.Config, _ *fakeCloud) { t.Setenv("SCW_SECRET_KEY", "") }},
		"kubeconfig unreadable":     {"kubeconfig", "kubeconfig", func(_ *testing.T, c *config.Config, _ *fakeCloud) { c.Kubeconfig = "/nonexistent/kubeconfig" }},
		"api unreachable":           {"kubeconfig", "API", func(_ *testing.T, _ *config.Config, f *fakeCloud) { f.newKubeErr = errors.New("dial tcp: refused") }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeCloud("v1.37.1")
			cfg := cloudCfg(t)
			tc.mutate(t, cfg, f)
			res, ok := runCloud(t, cfg, f)
			if ok {
				t.Fatal("checks passed")
			}
			r := res[tc.check]
			if r.OK || !strings.Contains(r.Message, tc.want) {
				t.Errorf("%s = %+v, want a failure mentioning %q", tc.check, r, tc.want)
			}
		})
	}
}

func TestCloudChecks_kubeChecksSkippedWhenAPIUnreachable(t *testing.T) {
	f := newFakeCloud("v1.37.1")
	f.newKubeErr = errors.New("dial tcp: refused")
	res, _ := runCloud(t, cloudCfg(t), f)
	for _, n := range []string{"k8s-version", "nodes", "storage-class", "cluster-admin"} {
		if res[n].OK || !strings.Contains(res[n].Message, "non vérifié") {
			t.Errorf("%s = %+v", n, res[n])
		}
	}
	if !res["registry"].OK || !res["dns"].OK {
		t.Error("checks independent of the cluster should still run")
	}
}

func TestCloudChecks_dns01Credentials(t *testing.T) {
	f := newFakeCloud("v1.37.1")
	cfg := cloudCfg(t)
	cfg.TLS.Mode = "dns01"
	cfg.DNS.CredentialsFile = filepath.Join(t.TempDir(), "app-credentials")
	res, ok := runCloud(t, cfg, f)
	if ok || res["dns-credentials"].OK {
		t.Fatalf("missing credentials file accepted: %+v", res["dns-credentials"])
	}
	if err := os.WriteFile(cfg.DNS.CredentialsFile, []byte("SCW_ACCESS_KEY=SCWX\nSCW_SECRET_KEY=dns-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, ok = runCloud(t, cfg, f)
	if !ok || !res["dns-credentials"].OK {
		t.Fatalf("dns-credentials = %+v", res["dns-credentials"])
	}
	if strings.Contains(res["dns-credentials"].Message, "dns-secret") {
		t.Error("message leaks the DNS secret key")
	}
}

func TestCloudChecks_registryPullCredentials(t *testing.T) {
	f := newFakeCloud("v1.37.1")
	cfg := cloudCfg(t)
	if res, _ := runCloud(t, cfg, f); func() bool { _, ok := res["registry-pull-credentials"]; return ok }() {
		t.Fatal("pull credentials checked without registry.pullAuth")
	}
	cfg.Registry.PullAuth.CredentialsFile = filepath.Join(t.TempDir(), "pull-credentials")
	res, ok := runCloud(t, cfg, f)
	if ok || res["registry-pull-credentials"].OK || !strings.Contains(res["registry-pull-credentials"].Fix, "ContainerRegistryReadOnly") {
		t.Fatalf("missing pull credentials file accepted: %+v", res["registry-pull-credentials"])
	}
	if err := os.WriteFile(cfg.Registry.PullAuth.CredentialsFile, []byte("SCW_ACCESS_KEY=SCWX\nSCW_SECRET_KEY=pull-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, ok = runCloud(t, cfg, f)
	if !ok || !res["registry-pull-credentials"].OK {
		t.Fatalf("registry-pull-credentials = %+v", res["registry-pull-credentials"])
	}
	if strings.Contains(res["registry-pull-credentials"].Message, "pull-secret") {
		t.Error("message leaks the pull secret key")
	}
	// The registry ping keeps the push credentials.
	if b, isBasic := f.auth.(*authn.Basic); !isBasic || b.Password != "s3cret" {
		t.Errorf("registry pinged with %#v, want the push credentials", f.auth)
	}
}

func TestChecks_cloudProfileUsesCloudChecks(t *testing.T) {
	cfg := cloudCfg(t)
	checks := Checks(cfg, nil, nil)
	if len(checks) != len(CloudChecks(cfg, CloudEnv{})) {
		t.Fatalf("Checks(cloud) returned %d checks", len(checks))
	}
}

func gpuNode(name string, gpus string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse(gpus)},
		},
	}
}

func TestCloudChecks_gpuIsAWarningNeverAFailure(t *testing.T) {
	cases := map[string]struct {
		nodes    []*corev1.Node
		wantWarn bool
		want     string
	}{
		"no gpu node":      {nil, true, "aucun nœud GPU : les modèles vLLM resteront en attente"},
		"gpu node":         {[]*corev1.Node{gpuNode("gpu-1", "1")}, false, "1 nœud(s) GPU"},
		"zero allocatable": {[]*corev1.Node{gpuNode("gpu-1", "0")}, true, "aucun nœud GPU"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeCloud("v1.37.1")
			for _, n := range tc.nodes {
				if _, err := f.cs.CoreV1().Nodes().Create(context.Background(), n, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			res, ok := runCloud(t, cloudCfg(t), f)
			if !ok {
				t.Fatalf("the preflight failed: %+v", res)
			}
			r := res["gpu"]
			if !r.OK || r.Warn != tc.wantWarn || !strings.Contains(r.Message, tc.want) {
				t.Errorf("gpu = %+v, want OK, warn=%v, message containing %q", r, tc.wantWarn, tc.want)
			}
		})
	}
}

func TestRender_warningHasItsOwnMarkAndKeepsTheFix(t *testing.T) {
	var b strings.Builder
	Render(&b, []Result{{Name: "gpu", OK: true, Warn: true, Message: "aucun nœud GPU", Fix: "allumez le pool"}})
	if got, want := b.String(), "! gpu              aucun nœud GPU\n    → allumez le pool\n"; got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
}

func TestCloudChecks_gpuNeverFails(t *testing.T) {
	t.Run("node list error", func(t *testing.T) {
		f := newFakeCloud("v1.37.1")
		calls := 0
		f.cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
			calls++
			if calls < 2 { // the nodes check passes, the gpu check fails
				return false, nil, nil
			}
			return true, nil, errors.New("boom")
		})
		res, ok := runCloud(t, cloudCfg(t), f)
		if !ok {
			t.Fatalf("the preflight failed: %+v", res)
		}
		r := res["gpu"]
		if !r.OK || !r.Warn || !strings.Contains(r.Message, "lecture des nœuds impossible : boom") {
			t.Errorf("gpu = %+v", r)
		}
	})
	t.Run("API unreachable", func(t *testing.T) {
		f := newFakeCloud("v1.37.1")
		f.newKubeErr = errors.New("dial tcp: refused")
		res, _ := runCloud(t, cloudCfg(t), f)
		r := res["gpu"]
		if !r.OK || !r.Warn || !strings.Contains(r.Message, "non vérifié") {
			t.Errorf("gpu = %+v", r)
		}
	})
}
