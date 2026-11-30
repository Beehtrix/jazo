// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package kube

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestApplyCredentialSecret_createsUpdatesAndKeeps(t *testing.T) {
	cs := kubefake.NewSimpleClientset()
	c := &Client{Typed: cs}
	ctx := context.Background()
	typ := corev1.SecretTypeDockerConfigJson
	v1 := map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"r":{"password":"old"}}}`)}
	v2 := map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"r":{"password":"new"}}}`)}

	for i, step := range []struct {
		data map[string][]byte
		want SecretChange
	}{
		{v1, SecretCreated},
		{v1, SecretUnchanged},
		// The credentials were rotated: the Secret follows (Review Focus 4).
		{v2, SecretUpdated},
	} {
		got, err := c.ApplyCredentialSecret(ctx, "jazo-product", "jazo-registry", typ, step.data)
		if err != nil || got != step.want {
			t.Fatalf("step %d: ApplyCredentialSecret = %v, %v; want %v", i, got, err, step.want)
		}
	}
	s, err := cs.CoreV1().Secrets("jazo-product").Get(ctx, "jazo-registry", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Type != typ || string(s.Data[corev1.DockerConfigJsonKey]) != string(v2[corev1.DockerConfigJsonKey]) {
		t.Errorf("secret = %v %q", s.Type, s.Data)
	}
	if _, err := cs.CoreV1().Namespaces().Get(ctx, "jazo-product", metav1.GetOptions{}); err != nil {
		t.Errorf("namespace not ensured: %v", err)
	}
}

func TestApplyCredentialSecret_replacesWrongType(t *testing.T) {
	cs := kubefake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "flux-system", Name: "jazo-registry"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"x": []byte("y")},
	})
	c := &Client{Typed: cs}
	data := map[string][]byte{corev1.DockerConfigJsonKey: []byte("{}")}
	got, err := c.ApplyCredentialSecret(context.Background(), "flux-system", "jazo-registry", corev1.SecretTypeDockerConfigJson, data)
	if err != nil || got != SecretUpdated {
		t.Fatalf("got %v, %v", got, err)
	}
	s, _ := cs.CoreV1().Secrets("flux-system").Get(context.Background(), "jazo-registry", metav1.GetOptions{})
	if s.Type != corev1.SecretTypeDockerConfigJson || len(s.Data) != 1 {
		t.Errorf("secret = %v %v", s.Type, s.Data)
	}
}

func TestServiceLoadBalancerIP(t *testing.T) {
	sel := "gateway.envoyproxy.io/owning-gateway-name=jazo,gateway.envoyproxy.io/owning-gateway-namespace=jazo-gateway"
	labels := map[string]string{
		"gateway.envoyproxy.io/owning-gateway-name":      "jazo",
		"gateway.envoyproxy.io/owning-gateway-namespace": "jazo-gateway",
	}
	ctx := context.Background()

	c := &Client{Typed: kubefake.NewSimpleClientset()}
	if found, _, err := c.ServiceLoadBalancerIP(ctx, sel); err != nil || found {
		t.Fatalf("no Service: found=%v err=%v", found, err)
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "envoy-gateway-system", Name: "envoy-jazo-gateway-jazo-abc", Labels: labels},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer},
	}
	c = &Client{Typed: kubefake.NewSimpleClientset(svc)}
	if found, ip, err := c.ServiceLoadBalancerIP(ctx, sel); err != nil || !found || ip != "" {
		t.Fatalf("pending Service: found=%v ip=%q err=%v", found, ip, err)
	}
	svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "51.159.1.2"}}
	c = &Client{Typed: kubefake.NewSimpleClientset(svc)}
	if found, ip, err := c.ServiceLoadBalancerIP(ctx, sel); err != nil || !found || ip != "51.159.1.2" {
		t.Fatalf("bound Service: found=%v ip=%q err=%v", found, ip, err)
	}
}
