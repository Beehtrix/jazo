// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package flux

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"jazo.ai/platform/internal/kube"
)

const gw = "jazo-gateway"

func obj(apiVersion, kind, name string, owner [2]string, status map[string]any, spec map[string]any) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiVersion, "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": gw},
	}}
	if status != nil {
		o.Object["status"] = status
	}
	if spec != nil {
		o.Object["spec"] = spec
	}
	if owner[0] != "" {
		o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "x/v1", Kind: owner[0], Name: owner[1], UID: "u"}})
	}
	return o
}

func issuer(name, server string) *unstructured.Unstructured {
	o := obj("cert-manager.io/v1", "ClusterIssuer", name, [2]string{}, nil, map[string]any{"acme": map[string]any{"server": server}})
	o.SetNamespace("")
	return o
}

func localCA() *unstructured.Unstructured {
	o := obj("cert-manager.io/v1", "ClusterIssuer", "jazo-local-ca", [2]string{}, nil, map[string]any{"ca": map[string]any{"secretName": "x"}})
	o.SetNamespace("")
	return o
}

const prodServer = "https://acme-v02.api.letsencrypt.org/directory"

// certCluster builds a cluster with a not Ready Certificate "jazo-tls" for
// api.example.com (ACME ClusterIssuer "le"), one CertificateRequest "jazo-tls-1"
// (revision 1), an Order in orderState and a Challenge with the given state and
// reason, plus an optional Warning event on the Order.
func certCluster(orderState, chState, chReason, orderEvent string, extra ...runtime.Object) *kube.Client {
	notReady := map[string]any{"conditions": []any{cond("Ready", "False", "DoesNotExist", "Issuing certificate as Secret does not exist")}}
	cert := obj("cert-manager.io/v1", "Certificate", "jazo-tls", [2]string{}, notReady,
		map[string]any{"dnsNames": []any{"api.example.com"}, "issuerRef": map[string]any{"kind": "ClusterIssuer", "name": "le"}})
	cr := obj("cert-manager.io/v1", "CertificateRequest", "jazo-tls-1", [2]string{"Certificate", "jazo-tls"}, nil, nil)
	cr.SetAnnotations(map[string]string{"cert-manager.io/certificate-revision": "1"})
	objs := []runtime.Object{
		cert, cr, issuer("le", prodServer),
		obj("acme.cert-manager.io/v1", "Order", "jazo-tls-1-123", [2]string{"CertificateRequest", "jazo-tls-1"}, map[string]any{"state": orderState}, nil),
		obj("acme.cert-manager.io/v1", "Challenge", "jazo-tls-1-123-456", [2]string{"Order", "jazo-tls-1-123"}, map[string]any{"state": chState, "reason": chReason}, nil),
	}
	objs = append(objs, extra...)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		certificateGVR: "CertificateList", certificateRequestGVR: "CertificateRequestList",
		orderGVR: "OrderList", challengeGVR: "ChallengeList",
		clusterIssuerGVR: "ClusterIssuerList", issuerGVR: "IssuerList",
		kustomizationGVR: "KustomizationList", helmReleaseGVR: "HelmReleaseList",
	}, objs...)
	typed := kubefake.NewSimpleClientset()
	if orderEvent != "" {
		typed = kubefake.NewSimpleClientset(&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "e1", Namespace: gw},
			InvolvedObject: corev1.ObjectReference{Kind: "Order", Name: "jazo-tls-1-123"},
			Type:           "Warning", Reason: "Failed", Message: orderEvent,
		})
	}
	return &kube.Client{Dynamic: dyn, Typed: typed}
}

func check(c *kube.Client, progress func(string)) error {
	return NewCertificateDiagnostics(context.Background(), c, gw).Check(context.Background(), progress)
}

func TestCertificateDiagnostics_reportsPendingChallenge(t *testing.T) {
	c := certCluster("pending", "pending", "Waiting for DNS-01 challenge propagation: NXDOMAIN looking up TXT", "")
	d := NewCertificateDiagnostics(context.Background(), c, gw)
	var lines []string
	for i := 0; i < 3; i++ { // same reason: printed once
		if err := d.Check(context.Background(), func(s string) { lines = append(lines, s) }); err != nil {
			t.Fatalf("pending must not fail fast: %v", err)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "certificat jazo-tls : challenge pending : Waiting for DNS-01") {
		t.Fatalf("lines = %q", lines)
	}
}

func TestCertificateDiagnostics_failsFastOnRateLimit(t *testing.T) {
	c := certCluster("pending", "pending", "", "too many certificates already issued for \"example.com\"")
	err := check(c, nil)
	if err == nil || !strings.Contains(err.Error(), "certificat refusé par Let's Encrypt pour api.example.com") ||
		!strings.Contains(err.Error(), "too many certificates") || !strings.Contains(err.Error(), "staging") {
		t.Fatalf("err = %v", err)
	}
}

func TestCertificateDiagnostics_failsFastOnWebhookAuth(t *testing.T) {
	c := certCluster("pending", "errored", "scaleway webhook: 403 Forbidden: invalid credentials", "")
	err := check(c, nil)
	if err == nil || !strings.Contains(err.Error(), "scaleway-dns") || !strings.Contains(err.Error(), "api.example.com") {
		t.Fatalf("err = %v", err)
	}
}

func TestCertificateDiagnostics_ignoresMissingCRDs(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{certificateGVR: "CertificateList"})
	dyn.PrependReactor("list", "certificates", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}}
	})
	called := false
	if err := check(&kube.Client{Dynamic: dyn}, func(string) { called = true }); err != nil || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestCertificateDiagnostics_watchSkipsWhenReady(t *testing.T) {
	c := certCluster("pending", "errored", "scaleway webhook: 403 Forbidden", "")
	calls := 0
	c.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("*", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return false, nil, nil
	})
	d := NewCertificateDiagnostics(context.Background(), c, gw)
	ready := []Status{{Kind: "Kustomization", Name: "infra-configs", Ready: true}}
	if err := d.Watch(ready, nil); err != nil || calls != 0 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	if err := d.Watch([]Status{{Kind: "Kustomization", Name: "infra-configs"}}, nil); err == nil {
		t.Fatal("expected failure when not Ready")
	}
}

func TestCertificateDiagnostics_ignoresStaleFailedRequest(t *testing.T) {
	old := obj("cert-manager.io/v1", "CertificateRequest", "jazo-tls-0", [2]string{"Certificate", "jazo-tls"}, nil, nil)
	old.SetAnnotations(map[string]string{"cert-manager.io/certificate-revision": "0"})
	oldOrder := obj("acme.cert-manager.io/v1", "Order", "old-order", [2]string{"CertificateRequest", "jazo-tls-0"},
		map[string]any{"state": "errored", "reason": "too many certificates already issued"}, nil)
	c := certCluster("pending", "pending", "Waiting for HTTP-01", "", old, oldOrder)
	if err := check(c, nil); err != nil {
		t.Fatalf("stale request must not fail the install: %v", err)
	}
}

func TestCertificateDiagnostics_authWithoutWebhookContextIsNotFatal(t *testing.T) {
	c := certCluster("errored", "errored", "acme: error code 403 from somewhere", "")
	if err := check(c, nil); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestCertificateDiagnostics_pendingNoSuchHostIsNotFatal(t *testing.T) {
	c := certCluster("pending", "pending", "dial tcp: lookup ns1: no such host", "")
	if err := check(c, nil); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestCertificateDiagnostics_invalidOrderNXDOMAINIsFatal(t *testing.T) {
	c := certCluster("invalid", "pending", "", "")
	order, _ := c.Dynamic.Resource(orderGVR).Namespace(gw).Get(context.Background(), "jazo-tls-1-123", metav1.GetOptions{})
	_ = unstructured.SetNestedField(order.Object, "NXDOMAIN looking up A for api.example.com", "status", "reason")
	if _, err := c.Dynamic.Resource(orderGVR).Namespace(gw).Update(context.Background(), order, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	err := check(c, nil)
	if err == nil || !strings.Contains(err.Error(), "enregistrements DNS") {
		t.Fatalf("err = %v", err)
	}
}

func TestCertificateDiagnostics_skipsNonACMEIssuer(t *testing.T) {
	c := certCluster("errored", "errored", "too many certificates", "")
	cert, _ := c.Dynamic.Resource(certificateGVR).Namespace(gw).Get(context.Background(), "jazo-tls", metav1.GetOptions{})
	_ = unstructured.SetNestedField(cert.Object, "jazo-local-ca", "spec", "issuerRef", "name")
	_, _ = c.Dynamic.Resource(certificateGVR).Namespace(gw).Update(context.Background(), cert, metav1.UpdateOptions{})
	_, _ = c.Dynamic.Resource(clusterIssuerGVR).Create(context.Background(), localCA(), metav1.CreateOptions{})
	if err := check(c, func(string) { t.Fatal("no line for a local CA certificate") }); err != nil {
		t.Fatal(err)
	}
}

func TestWaitReady_explainsCertificateFailure(t *testing.T) {
	useFakeClock(t)
	ks := fluxObj(kustomizationGVR, "Kustomization", "infra-configs", cond("Ready", "False", "HealthCheckFailed", "Certificate not ready"))
	c := certCluster("pending", "pending", "", "too many certificates already issued for \"example.com\"", ks)
	d := NewCertificateDiagnostics(context.Background(), c, gw)
	err := WaitReady(context.Background(), c, WaitOptions{
		Timeout: time.Minute,
		OnPoll:  func(st []Status) error { return d.Watch(st, nil) },
	})
	if err == nil || !strings.Contains(err.Error(), "too many certificates") || !strings.Contains(err.Error(), "api.example.com") {
		t.Fatalf("err = %v", err)
	}
}
