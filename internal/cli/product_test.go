// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/state"
)

// harness runs jazo commands against a fake API server. When operator is
// set, applying a product object also does what the operator would: Ready
// condition, key Secret, model phase.
type harness struct {
	t        *testing.T
	c        *product.Client
	operator bool
	// keyRefused makes the fake operator refuse ApiKeys with ModelNotAllowed.
	keyRefused bool
	// tenantNotReady makes the fake operator set Ready=False on Tenants.
	tenantNotReady bool
	// aliasConflict, when set, is the message of the AliasConflict condition
	// the fake operator sets on ModelDeployments.
	aliasConflict string
	// modelReady, when set, replaces the Ready condition the fake operator
	// sets on ModelDeployments.
	modelReady *metav1.Condition
	built      int
	// kubeconfig is the kubeconfig the last client was built from.
	kubeconfig string
	// afterWrite, when set, runs after every Create and Update.
	afterWrite func()
	// tenantDeleteErr, when set, is what the cluster answers to the deletion
	// of a Tenant.
	tenantDeleteErr error
}

func newHarness(t *testing.T, objs ...client.Object) *harness {
	t.Helper()
	t.Setenv("JAZO_HOME", t.TempDir())
	for _, st := range []*state.Cluster{{Name: "jazo", Kubeconfig: "/nonexistent/kubeconfig"}, {Name: "prod", Kubeconfig: "/prod/kubeconfig"}} {
		if err := state.Save(st); err != nil {
			t.Fatal(err)
		}
	}
	s, err := product.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, operator: true}
	cl := fake.NewClientBuilder().WithScheme(s).
		WithStatusSubresource(&v1alpha1.Tenant{}, &v1alpha1.ApiKey{}, &v1alpha1.ModelDeployment{}).
		WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if err := cl.Create(ctx, obj, opts...); err != nil {
					return err
				}
				if h.afterWrite != nil {
					h.afterWrite()
				}
				return nil
			},
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if err := cl.Update(ctx, obj, opts...); err != nil {
					return err
				}
				if h.afterWrite != nil {
					h.afterWrite()
				}
				return nil
			},
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, tenant := obj.(*v1alpha1.Tenant); tenant && h.tenantDeleteErr != nil {
					return h.tenantDeleteErr
				}
				return cl.Delete(ctx, obj, opts...)
			},
			Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				if err := cl.Apply(ctx, obj, opts...); err != nil {
					return err
				}
				if h.operator {
					h.reconcile(ctx, cl, obj)
				}
				return nil
			}}).Build()
	h.c = &product.Client{C: cl, Interval: time.Millisecond}

	prevNew, prevTimeouts := newProductClient, productTimeouts
	newProductClient = func(kubeconfig string) (*product.Client, error) {
		h.kubeconfig = kubeconfig
		h.built++
		return h.c, nil
	}
	productTimeouts = timeouts{TenantReady: 50 * time.Millisecond, TenantGone: time.Second, KeySecret: 50 * time.Millisecond, KeyGone: time.Second, ModelReady: 50 * time.Millisecond, ModelGone: time.Second}
	t.Cleanup(func() { newProductClient, productTimeouts = prevNew, prevTimeouts })
	return h
}

func (h *harness) reconcile(ctx context.Context, cl client.Client, ac runtime.ApplyConfiguration) {
	h.t.Helper()
	raw, err := json.Marshal(ac)
	if err != nil {
		h.t.Fatal(err)
	}
	var u unstructured.Unstructured
	if err := json.Unmarshal(raw, &u.Object); err != nil {
		h.t.Fatal(err)
	}
	key := client.ObjectKey{Namespace: u.GetNamespace(), Name: u.GetName()}
	ready := metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonReconciled}
	switch u.GetKind() {
	case "Tenant":
		var tn v1alpha1.Tenant
		h.must(cl.Get(ctx, key, &tn))
		tn.Status.Namespace = "tenant-" + tn.Name
		if h.tenantNotReady {
			ready = metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonKeycloakUnavailable, Message: "keycloak is down"}
		}
		meta.SetStatusCondition(&tn.Status.Conditions, ready)
		h.must(cl.Status().Update(ctx, &tn))
	case "ApiKey":
		var k v1alpha1.ApiKey
		h.must(cl.Get(ctx, key, &k))
		if h.keyRefused {
			meta.SetStatusCondition(&k.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonModelNotAllowed, Message: `model "gpt" is not allowed for tenant acme`})
			h.must(cl.Status().Update(ctx, &k))
			return
		}
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: k.Namespace, Name: k.Name + "-apikey"}, Data: map[string][]byte{"api-key": []byte("sk-test-" + k.Name)}}
		h.must(cl.Create(ctx, sec))
		k.Status.SecretRef = &corev1.LocalObjectReference{Name: sec.Name}
		k.Status.KeyAlias = k.Namespace + "/" + k.Name
		meta.SetStatusCondition(&k.Status.Conditions, ready)
		h.must(cl.Status().Update(ctx, &k))
	case "ModelDeployment":
		var md v1alpha1.ModelDeployment
		h.must(cl.Get(ctx, key, &md))
		md.Status.Phase = "Downloading"
		if h.modelReady != nil {
			ready, md.Status.Phase = *h.modelReady, "Pending"
		}
		meta.SetStatusCondition(&md.Status.Conditions, ready)
		if h.aliasConflict != "" {
			meta.SetStatusCondition(&md.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionAliasConflict,
				Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonAliasConflict, Message: h.aliasConflict})
		}
		h.must(cl.Status().Update(ctx, &md))
	}
}

func (h *harness) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

// run executes jazo with args and stdin, returning stdout, stderr and the error.
func (h *harness) run(stdin string, args ...string) (string, string, error) {
	return h.runContext(context.Background(), stdin, args...)
}

// runContext is run under ctx, the context an interruption cancels.
func (h *harness) runContext(ctx context.Context, stdin string, args ...string) (string, string, error) {
	var out, errOut bytes.Buffer
	cmd := NewRootCmd("dev")
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return out.String(), errOut.String(), err
}

// ok runs jazo and fails the test on an error or any stderr output.
func (h *harness) ok(args ...string) string {
	h.t.Helper()
	out, errOut, err := h.run("", args...)
	if err != nil || errOut != "" {
		h.t.Fatalf("jazo %s: err = %v, stderr = %q, stdout = %q", strings.Join(args, " "), err, errOut, out)
	}
	return out
}

// fails runs jazo, expects an error and returns stdout and stderr.
func (h *harness) fails(args ...string) (string, string) {
	h.t.Helper()
	out, errOut, err := h.run("", args...)
	if err == nil {
		h.t.Fatalf("jazo %s: want an error, stdout = %q", strings.Join(args, " "), out)
	}
	if !strings.HasPrefix(errOut, "Erreur : ") {
		h.t.Errorf("stderr = %q, want the « Erreur : » prefix", errOut)
	}
	return out, errOut
}

func readyCond(status metav1.ConditionStatus, reason string) metav1.Condition {
	return metav1.Condition{Type: v1alpha1.ConditionReady, Status: status, Reason: reason, LastTransitionTime: metav1.Now()}
}

func tenant(name, display string, quota, usage int64, conds ...metav1.Condition) *v1alpha1.Tenant {
	return &v1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1alpha1.TenantSpec{DisplayName: display, TokenQuotaPerMonth: quota},
		Status:     v1alpha1.TenantStatus{Namespace: "tenant-" + name, Usage: v1alpha1.TenantUsage{Month: "2026-11", Tokens: usage}, Conditions: conds},
	}
}
