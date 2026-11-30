// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/artifact"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/k3d"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/operator/apikey"
	"jazo.ai/platform/internal/operator/common"
	"jazo.ai/platform/internal/preflight"
	"jazo.ai/platform/internal/secrets"
	"jazo.ai/platform/internal/state"
)

type recorder struct{ calls []string }

func (r *recorder) add(s string) { r.calls = append(r.calls, s) }

type fakeK3d struct {
	r                       *recorder
	registryExists, cluster bool
}

func (f *fakeK3d) RegistryExists(_ context.Context, name string) (bool, error) {
	f.r.add("k3d.RegistryExists " + name)
	return f.registryExists, nil
}

func (f *fakeK3d) CreateRegistry(_ context.Context, name string, port int) error {
	f.r.add("k3d.CreateRegistry " + name)
	_ = port
	return nil
}

func (f *fakeK3d) ClusterExists(_ context.Context, name string) (bool, error) {
	f.r.add("k3d.ClusterExists " + name)
	return f.cluster, nil
}

func (f *fakeK3d) CreateCluster(_ context.Context, name string, o k3d.ClusterOptions) error {
	f.r.add("k3d.CreateCluster " + name + " " + o.RegistryName)
	return nil
}

func (f *fakeK3d) WriteKubeconfig(_ context.Context, name, path string) error {
	f.r.add("k3d.WriteKubeconfig " + name)
	return state.WriteSecretFile(path, []byte("kubeconfig"))
}

type fakeKube struct {
	r       *recorder
	initErr *kube.InitFailure
	arch    string
	// configMaps holds the data of each EnsureConfigMap call, by "<ns>/<name>".
	configMaps map[string]map[string]string

	// applied are the objects given to ApplyYAML, in order.
	applied []map[string]any
	// adminSecret is the api-key of Secret tenant-default/default-admin-apikey; empty = absent.
	adminSecret string
	// apiKeyExists reports whether the ApiKey default-admin exists.
	apiKeyExists bool
	// misses is the number of Secret reads still answered with the current
	// (absent or stale) value after an ApiKey apply; then the operator "issues" the key.
	misses       int
	pendingIssue bool
	// neverIssue makes the operator never write the Secret.
	neverIssue bool
	// goneAfter is the number of ObjectExists calls still answering true after a delete
	// (the finalizer revoking the LiteLLM key).
	goneAfter int
	// issued are the keys the operator issues, in order; onIssue tells the LiteLLM fake.
	issued  []string
	onIssue func(key string)
	// apiKeyDeleting gives the existing ApiKey a deletionTimestamp.
	apiKeyDeleting bool
	// existsErr is returned by every ObjectExists call.
	existsErr error
	// tenantModels are the allowedModels of an existing default Tenant; nil =
	// absent. Applying the Tenant sets them.
	tenantModels []string
	// chatTenantModels are the allowedModels of an existing Tenant chat; nil =
	// absent. Applying the Tenant chat sets them.
	chatTenantModels []string
	// offered holds the annotation jazo.ai/shared-models-offered of the
	// Tenants default and chat, by name; absent = no annotation. ApplyYAML
	// records it.
	offered map[string]string
	// rv is the resourceVersion of the Tenants (one counter for both): an
	// apply that carries another one is refused with a conflict, as the API
	// server does. Every accepted apply and every beforeTenantApply change
	// moves it.
	rv int
	// beforeTenantApply, when set, runs before every apply of a Tenant, and
	// is where a test changes the cluster under the installer's feet (a
	// concurrent write).
	beforeTenantApply func(name string)
	// tenantApplies counts the applies of Tenants, accepted or not.
	tenantApplies int
	// tenantNotReady makes the default Tenant report Ready=False with reason
	// tenantReason (LiteLLMUnavailable when empty).
	tenantNotReady bool
	tenantReason   string
	// rootRevision is status.lastAppliedRevision of Kustomization jazo-root; empty = absent.
	rootRevision string
	// credSecrets are the Secrets written by ApplyCredentialSecret, by "<ns>/<name>".
	credSecrets map[string]credSecret
	// chatKeyMisses is the number of reads of the Open WebUI connection
	// Secret still answered without the key of the Tenant chat, and
	// chatRollMisses the number of reads of the Deployment answered, once
	// the key is there, with its new pod not ready yet. Zero and zero: the
	// chat is in service. onChatRead is told each read of the Secret.
	chatKeyMisses, chatRollMisses int
	chatReads                     int
	onChatRead                    func(n int)
	// lbFound and lbIP are the Envoy Service and its load balancer IP.
	lbFound bool
	lbIP    string
	lbErr   error
}

type credSecret struct {
	typ  corev1.SecretType
	data map[string][]byte
}

func (f *fakeKube) ApplyCredentialSecret(_ context.Context, ns, name string, typ corev1.SecretType, data map[string][]byte) (kube.SecretChange, error) {
	f.r.add("kube.ApplyCredentialSecret " + ns + "/" + name + " " + string(typ))
	key := ns + "/" + name
	old, ok := f.credSecrets[key]
	f.credSecrets[key] = credSecret{typ: typ, data: data}
	switch {
	case !ok:
		return kube.SecretCreated, nil
	case reflect.DeepEqual(old.data, data):
		return kube.SecretUnchanged, nil
	}
	return kube.SecretUpdated, nil
}

func (f *fakeKube) ServiceLoadBalancerIP(_ context.Context, selector string) (bool, string, error) {
	f.r.add("kube.ServiceLoadBalancerIP " + selector)
	return f.lbFound, f.lbIP, f.lbErr
}

const adminSecretRef = "tenant-default/default-admin-apikey"

func (f *fakeKube) ApplyYAML(_ context.Context, manifest []byte) ([]kube.Applied, error) {
	var obj map[string]any
	if err := yaml.Unmarshal(manifest, &obj); err != nil {
		return nil, err
	}
	u := unstructured.Unstructured{Object: obj}
	a := kube.Applied{GVK: u.GroupVersionKind(), Namespace: u.GetNamespace(), Name: u.GetName()}
	f.r.add("kube.Apply " + a.String())
	if a.GVK.Kind == "Tenant" {
		f.tenantApplies++
		if f.beforeTenantApply != nil {
			f.beforeTenantApply(a.Name)
		}
		if rv := u.GetResourceVersion(); rv != "" && rv != strconv.Itoa(f.rv) {
			return nil, apierrors.NewConflict(schema.GroupResource{Group: "jazo.ai", Resource: "tenants"}, a.Name,
				errors.New("the object has been modified"))
		}
		f.rv++
		if f.offered == nil {
			f.offered = map[string]string{}
		}
		if v, ok := u.GetAnnotations()[sharedModelsOfferedAnnotation]; ok {
			f.offered[a.Name] = v
		}
	}
	f.applied = append(f.applied, obj)
	if a.GVK.Kind == "Tenant" {
		models, _, _ := unstructured.NestedStringSlice(obj, "spec", "allowedModels")
		if a.Name == "chat" {
			f.chatTenantModels = append([]string{}, models...)
		} else {
			f.tenantModels = append([]string{}, models...)
		}
	}
	if a.GVK.Kind == "ApiKey" {
		if !f.apiKeyExists {
			f.misses, f.pendingIssue = 2, true
		}
		f.apiKeyExists = true
	}
	return []kube.Applied{a}, nil
}

func (f *fakeKube) DeleteObject(_ context.Context, gvk schema.GroupVersionKind, ns, name string) error {
	f.r.add("kube.Delete " + gvk.Kind + "/" + ns + "/" + name)
	return nil
}

func (f *fakeKube) ObjectExists(_ context.Context, gvk schema.GroupVersionKind, ns, name string) (bool, error) {
	f.r.add("kube.Exists " + gvk.Kind + "/" + ns + "/" + name)
	if f.existsErr != nil {
		return false, f.existsErr
	}
	if f.goneAfter > 0 {
		f.goneAfter--
		return true, nil
	}
	f.apiKeyExists, f.apiKeyDeleting = false, false
	return false, nil
}

func (f *fakeKube) GetObject(_ context.Context, gvk schema.GroupVersionKind, ns, name string) (*unstructured.Unstructured, error) {
	ref := gvk.Kind + "/" + name
	if ns != "" {
		ref = gvk.Kind + "/" + ns + "/" + name
	}
	f.r.add("kube.Get " + ref)
	obj := map[string]any{"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
		"metadata": map[string]any{"name": name, "namespace": ns}}
	switch {
	case gvk.Kind == "Tenant" && name == "chat":
		if f.chatTenantModels == nil {
			return nil, nil
		}
		models := make([]any, len(f.chatTenantModels))
		for i, m := range f.chatTenantModels {
			models[i] = m
		}
		obj["spec"] = map[string]any{"allowedModels": models, "chat": map[string]any{"enabled": true}}
		f.tenantMeta(obj, name)
	case gvk.Kind == "Tenant" && f.tenantModels != nil:
		models := make([]any, len(f.tenantModels))
		for i, m := range f.tenantModels {
			models[i] = m
		}
		obj["spec"] = map[string]any{"allowedModels": models}
		f.tenantMeta(obj, name)
		ready := map[string]any{"type": "Ready", "status": "True", "reason": "Reconciled"}
		if f.tenantNotReady {
			reason, service := "LiteLLMUnavailable", "LiteLLM"
			if f.tenantReason == "KeycloakUnavailable" {
				reason, service = f.tenantReason, "Keycloak"
			}
			ready = map[string]any{"type": "Ready", "status": "False", "reason": reason,
				"message": service + " admin API unavailable; retrying"}
		}
		obj["status"] = map[string]any{"conditions": []any{ready}}
	case gvk.Kind == "ApiKey" && f.apiKeyExists:
		if f.apiKeyDeleting {
			obj["metadata"].(map[string]any)["deletionTimestamp"] = "2026-11-08T10:00:00Z"
		}
	case gvk.Kind == "Secret" && ns+"/"+name == "jazo-chat/openwebui-connections":
		f.chatReads++
		if f.onChatRead != nil {
			f.onChatRead(f.chatReads)
		}
		if f.chatKeyMisses > 0 {
			f.chatKeyMisses--
			return fakeChatSecret(""), nil
		}
		return fakeChatSecret(fakeChatKey), nil
	case gvk.Kind == "Deployment" && ns+"/"+name == "jazo-chat/open-webui":
		if f.chatRollMisses > 0 {
			f.chatRollMisses--
			return fakeChatDeployment(fakeChatKey, 3, 3, 1, 1, 0), nil
		}
		return fakeChatDeployment(fakeChatKey, 3, 3, 1, 1, 1), nil
	case gvk.Kind == "Kustomization" && ns+"/"+name == "flux-system/jazo-root" && f.rootRevision != "":
		obj["status"] = map[string]any{"lastAppliedRevision": f.rootRevision}
	default:
		return nil, nil
	}
	return &unstructured.Unstructured{Object: obj}, nil
}

// tenantMeta sets the resourceVersion and the offered-models annotation of a
// Tenant the fake returns.
func (f *fakeKube) tenantMeta(obj map[string]any, name string) {
	md := obj["metadata"].(map[string]any)
	md["resourceVersion"] = strconv.Itoa(f.rv)
	if v, ok := f.offered[name]; ok {
		md["annotations"] = map[string]any{sharedModelsOfferedAnnotation: v}
	}
}

// appliedKind returns the applied objects of kind.
func (f *fakeKube) appliedKind(kind string) []map[string]any {
	var out []map[string]any
	for _, o := range f.applied {
		if o["kind"] == kind {
			out = append(out, o)
		}
	}
	return out
}

func (f *fakeKube) NodeArchitecture(context.Context) (string, error) {
	f.r.add("kube.NodeArchitecture")
	return f.arch, nil
}

func (f *fakeKube) FailedInitContainer(_ context.Context, ns string) (*kube.InitFailure, error) {
	f.r.add("kube.FailedInitContainer " + ns)
	return f.initErr, nil
}

func (f *fakeKube) EnsureSecrets(context.Context) (*secrets.ClusterSecrets, error) {
	f.r.add("kube.EnsureSecrets")
	return &secrets.ClusterSecrets{LiteLLMMasterKey: "sk-master"}, nil
}

func (f *fakeKube) EnsureConfigMap(_ context.Context, ns, name string, data map[string]string) error {
	f.r.add("kube.EnsureConfigMap " + ns + "/" + name + " " + data["JAZO_DOMAIN"])
	f.configMaps[ns+"/"+name] = data
	return nil
}

func (f *fakeKube) ReadConfigMap(_ context.Context, ns, name string) (map[string]string, error) {
	f.r.add("kube.ReadConfigMap " + ns + "/" + name)
	data, ok := f.configMaps[ns+"/"+name]
	if !ok {
		return nil, errors.New(`configmaps "` + name + `" not found`)
	}
	return data, nil
}

func (f *fakeKube) ReadSecretKey(_ context.Context, ns, name, key string) ([]byte, error) {
	f.r.add("kube.ReadSecretKey " + ns + "/" + name + " " + key)
	if ns+"/"+name != adminSecretRef {
		return []byte("CA-PEM"), nil
	}
	if f.misses > 0 {
		f.misses--
	} else if f.pendingIssue && !f.neverIssue {
		f.pendingIssue = false
		k := "sk-admin"
		if n := len(f.issued); n > 0 {
			k = "sk-admin-" + strconv.Itoa(n+1)
		}
		f.issued = append(f.issued, k)
		f.adminSecret = k
		if f.onIssue != nil {
			f.onIssue(k)
		}
	}
	if f.adminSecret == "" {
		return nil, errors.New(`secrets "default-admin-apikey" not found`)
	}
	return []byte(f.adminSecret), nil
}

type fakeFlux struct {
	r       *recorder
	sources []flux.Source // every Bootstrap source, in order
}

func (f *fakeFlux) Install(context.Context, kubeAPI, io.Writer) error {
	f.r.add("flux.Install")
	return nil
}

func (f *fakeFlux) Bootstrap(_ context.Context, _ kubeAPI, s flux.Source) error {
	f.r.add("flux.Bootstrap " + s.URL + " " + s.Tag + " " + s.Path)
	f.sources = append(f.sources, s)
	return nil
}

func (f *fakeFlux) WaitReady(_ context.Context, _ kubeAPI, o flux.WaitOptions) error {
	f.r.add("flux.WaitReady " + o.Timeout.String() + " " + o.Revision)
	rev := o.Revision
	if !strings.Contains(rev, "@") {
		rev += "@sha256:abc"
	}
	tag, _, _ := strings.Cut(rev, "@")
	o.OnUpdate([]flux.Status{{Kind: "Kustomization", Namespace: "flux-system", Name: "platform-apps", Reason: "Progressing"}})
	// Same tag, previous content: still pending.
	o.OnUpdate([]flux.Status{{Kind: "Kustomization", Namespace: "flux-system", Name: "platform-apps", Ready: true, Revision: tag + "@sha256:000"}})
	o.OnUpdate([]flux.Status{{Kind: "Kustomization", Namespace: "flux-system", Name: "platform-apps", Ready: true, Revision: rev}})
	return nil
}

// fakeLiteLLM is one client, bound to key; the shared litellmState plays the server.
type fakeLiteLLM struct {
	r   *recorder
	key string
	srv *litellmState
}

type litellmState struct {
	validKeys map[string]bool
	// deleteErr is returned by DeleteKeyByAlias.
	deleteErr error
}

func (f *fakeLiteLLM) DeleteKeyByAlias(_ context.Context, alias string) error {
	f.r.add("litellm.DeleteKeyByAlias " + alias + " " + f.key)
	return f.srv.deleteErr
}

func (f *fakeLiteLLM) Health(context.Context) error { f.r.add("litellm.Health"); return nil }

func (f *fakeLiteLLM) Models(context.Context) ([]string, error) {
	f.r.add("litellm.Models " + f.key)
	if !f.srv.validKeys[f.key] {
		return nil, &litellm.StatusError{Method: "GET", Path: "/v1/models", Status: 401, Body: "Authentication Error"}
	}
	return []string{"chat-default"}, nil
}

// clock advances by step on every call.
type clock struct {
	t    time.Time
	step time.Duration
}

func (c *clock) now() time.Time { t := c.t; c.t = c.t.Add(c.step); return t }

type harness struct {
	inst *Installer
	rec  *recorder
	k3d  *fakeK3d
	kube *fakeKube
	llm  *litellmState
	out  *bytes.Buffer
	dir  string
	// pushed are the images given to PushImage, by reference.
	pushed map[string]v1.Image
	// artifactDigest is returned by Push; meta is the metadata of the last push.
	artifactDigest string
	meta           artifact.Meta
	// auths are the credentials given to Push and PushImage, by reference.
	auths map[string]authn.Authenticator
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("JAZO_HOME", t.TempDir())
	rec := &recorder{}
	fk := &fakeK3d{r: rec}
	llm := &litellmState{validKeys: map[string]bool{}}
	fkube := &fakeKube{r: rec, arch: "arm64", configMaps: map[string]map[string]string{},
		credSecrets: map[string]credSecret{},
		onIssue:     func(k string) { llm.validKeys[k] = true }}
	pushed := map[string]v1.Image{}
	model, err := os.ReadFile("../../platform-core/models/local/qwen2-5-0-5b.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cloudModel, err := os.ReadFile("../../platform-core/models/cloud/qwen2-5-0-5b.yaml")
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	clk := &clock{t: time.Unix(1_700_000_000, 0), step: time.Second}
	cfg := config.Default(config.ProfileLocal)
	h := &harness{rec: rec, k3d: fk, kube: fkube, llm: llm, out: out, dir: state.Dir(cfg.Name), pushed: pushed,
		artifactDigest: "sha256:abc", auths: map[string]authn.Authenticator{}}
	h.inst = &Installer{
		Cfg:     cfg,
		Version: "v0.1.0",
		Source: fstest.MapFS{
			"platform-core/clusters/local/kustomization.yaml": {Data: []byte("x")},
			"platform-core/models/local/kustomization.yaml": {Data: []byte(
				"apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [qwen2-5-0-5b.yaml]\n")},
			"platform-core/models/local/qwen2-5-0-5b.yaml":    {Data: model},
			"platform-core/clusters/cloud/kustomization.yaml": {Data: []byte("x")},
			"platform-core/models/cloud/qwen2-5-0-5b.yaml":    {Data: cloudModel},
			// A dedicated instance (tenant namespace) is not part of the shared catalogue.
			"platform-core/models/local/acme.yaml": {Data: []byte(
				"apiVersion: jazo.ai/v1alpha1\nkind: ModelDeployment\nmetadata: {name: big, namespace: tenant-acme}\nspec: {model: big-model, aliases: [acme-chat]}\n")},
		},
		SourceRoot: "platform-core",
		Deps: Deps{
			Preflight: func(context.Context) ([]preflight.Result, bool) {
				rec.add("preflight")
				return []preflight.Result{{Name: "docker", OK: true}}, true
			},
			K3d: fk,
			NewKube: func(kubeconfig string) (kubeAPI, error) {
				rec.add("kube.New " + filepath.Base(kubeconfig))
				return fkube, nil
			},
			Push: func(_ context.Context, dir, ref string, m artifact.Meta, auth authn.Authenticator) (string, error) {
				if _, err := os.Stat(filepath.Join(dir, "clusters", string(h.inst.Cfg.Profile), "kustomization.yaml")); err != nil {
					t.Errorf("push: staged tree missing: %v", err)
				}
				rec.add("push " + ref + " " + m.Revision)
				h.meta = m
				h.auths[ref] = auth
				return ref[:strings.LastIndex(ref, ":")] + "@" + h.artifactDigest, nil
			},
			OperatorBinary: func(arch string) ([]byte, error) {
				rec.add("operatorBinary " + arch)
				return []byte("operator-" + arch), nil
			},
			APIBinary: func(arch string) ([]byte, error) {
				rec.add("apiBinary " + arch)
				return []byte("api-" + arch), nil
			},
			PushImage: func(_ context.Context, ref string, img v1.Image, auth authn.Authenticator) (string, error) {
				rec.add("pushImage " + ref)
				pushed[ref] = img
				h.auths[ref] = auth
				d, err := img.Digest()
				if err != nil {
					return "", err
				}
				return ref[:strings.LastIndex(ref, ":")] + "@" + d.String(), nil
			},
			Flux: &fakeFlux{r: rec},
			LiteLLM: func(baseURL, key string, ca []byte) (litellmAPI, error) {
				rec.add("litellm.New " + baseURL + " " + key + " " + string(ca))
				return &fakeLiteLLM{r: rec, key: key, srv: llm}, nil
			},
			Now:     clk.now,
			Out:     out,
			KeyWait: KeyWait{Interval: time.Millisecond},
		},
	}
	return h
}

func TestRun_happyPath_callsStepsInOrder(t *testing.T) {
	h := newHarness(t)
	st, err := h.inst.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	want := []string{
		"preflight",
		"k3d.RegistryExists jazo-registry",
		"k3d.CreateRegistry jazo-registry",
		"k3d.ClusterExists jazo",
		"k3d.CreateCluster jazo jazo-registry",
		"k3d.WriteKubeconfig jazo",
		"kube.New kubeconfig",
		"flux.Install",
		"kube.NodeArchitecture",
		"operatorBinary arm64",
		"pushImage localhost:5111/jazo/operator:v0.1.0",
		"apiBinary arm64",
		"pushImage localhost:5111/jazo/api:v0.1.0",
		"push localhost:5111/jazo/platform-core:v0.1.0 v0.1.0",
		"kube.EnsureSecrets",
		"kube.EnsureConfigMap flux-system/jazo-cluster-vars 127.0.0.1.sslip.io",
		"kube.EnsureConfigMap jazo-product/jazo-cluster-vars 127.0.0.1.sslip.io",
		"flux.Bootstrap oci://k3d-jazo-registry:5000/jazo/platform-core v0.1.0 ./clusters/local",
		"flux.WaitReady 20m0s v0.1.0@sha256:abc",
		"kube.ReadSecretKey cert-manager/jazo-local-ca tls.crt",
		"kube.Get Tenant/default",
		"kube.Apply Tenant/default",
		"kube.Get Tenant/chat",
		"kube.Apply Tenant/chat",
		"kube.Get Tenant/default",
		"kube.Get ApiKey/tenant-default/default-admin",
		"kube.ReadSecretKey tenant-default/default-admin-apikey api-key",
		"kube.Apply ApiKey/tenant-default/default-admin",
		"kube.ReadSecretKey tenant-default/default-admin-apikey api-key",
		"kube.ReadSecretKey tenant-default/default-admin-apikey api-key",
		"kube.ReadSecretKey tenant-default/default-admin-apikey api-key",
		"litellm.New https://api.127.0.0.1.sslip.io:8443 sk-admin CA-PEM",
		"litellm.Health",
		"litellm.Models sk-admin",
		"kube.Get Secret/jazo-chat/openwebui-connections",
		"kube.Get Deployment/jazo-chat/open-webui",
	}
	if !reflect.DeepEqual(h.rec.calls, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(h.rec.calls, "\n"), strings.Join(want, "\n"))
	}

	for n := 1; n <= 9; n++ {
		if !strings.Contains(h.out.String(), "["+string(rune('0'+n))+"/9]") {
			t.Errorf("output lacks step [%d/9]:\n%s", n, h.out)
		}
	}
	for _, s := range []string{
		"⏳ Kustomization/flux-system/platform-apps — Progressing",
		"⏳ Kustomization/flux-system/platform-apps (révision en attente)",
		"✔ Kustomization/flux-system/platform-apps (",
		"clé d'administration émise par l'opérateur (ApiKey tenant-default/default-admin)",
		"Keycloak (SSO Grafana et interface de chat) : utilisateur admin",
		"https://api.127.0.0.1.sslip.io:8443",
		"https://auth.127.0.0.1.sslip.io:8443",
		"https://grafana.127.0.0.1.sslip.io:8443",
		"Interface de chat       : https://chat.127.0.0.1.sslip.io:8443",
		"--cacert",
		"chat-default",
		"jazo status --show-secrets",
	} {
		if !strings.Contains(h.out.String(), s) {
			t.Errorf("output lacks %q:\n%s", s, h.out)
		}
	}

	key, err := os.ReadFile(filepath.Join(h.dir, "admin.key"))
	if err != nil || string(key) != "sk-admin" {
		t.Fatalf("admin.key = %q, %v", key, err)
	}
	ca, err := os.ReadFile(filepath.Join(h.dir, "ca.crt"))
	if err != nil || string(ca) != "CA-PEM" {
		t.Fatalf("ca.crt = %q, %v", ca, err)
	}
	if fi, _ := os.Stat(filepath.Join(h.dir, "admin.key")); fi.Mode().Perm() != 0o600 {
		t.Errorf("admin.key mode = %v", fi.Mode().Perm())
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if saved.Endpoints["grafana"] != "https://grafana.127.0.0.1.sslip.io:8443" || saved.PlatformCoreVersion != "v0.1.0" {
		t.Errorf("saved state = %+v", saved)
	}
	if st.AdminKeyPath != filepath.Join(h.dir, "admin.key") || st.CACertPath != filepath.Join(h.dir, "ca.crt") {
		t.Errorf("state paths = %+v", st)
	}
}

func TestRun_pushesOperatorImageWithArtifactTag(t *testing.T) {
	h := newHarness(t)
	h.inst.Version = "dev"
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	tag := "dev-1700000000"
	// The revision annotation is the version, not the tag: two dev builds of
	// the same content give the same artifact digest.
	if !contains(h.rec.calls, "push localhost:5111/jazo/platform-core:"+tag+" dev") {
		t.Fatalf("artifact not pushed with tag %s: %v", tag, h.rec.calls)
	}
	img, ok := h.pushed["localhost:5111/jazo/operator:"+tag]
	if !ok {
		t.Fatalf("operator image not pushed with tag %s: %v", tag, h.rec.calls)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if cf.Architecture != "arm64" || cf.OS != "linux" {
		t.Errorf("image platform = %s/%s, want linux/arm64 (node architecture)", cf.OS, cf.Architecture)
	}
	d, _ := img.Digest()
	if !strings.Contains(h.out.String(), "localhost:5111/jazo/operator@"+d.String()) {
		t.Errorf("output lacks the operator digest:\n%s", h.out)
	}
	// The artifact names the operator image: a new operator gives a new artifact digest.
	if got := h.meta.Annotations["ai.jazo.operator.digest"]; got != d.String() {
		t.Errorf("artifact annotation ai.jazo.operator.digest = %q, want %s", got, d)
	}
	vars := h.kube.configMaps["flux-system/jazo-cluster-vars"]
	// The operator reads the same variables from its own namespace (envFrom).
	if got := h.kube.configMaps["jazo-product/jazo-cluster-vars"]; !reflect.DeepEqual(got, vars) {
		t.Errorf("jazo-product/jazo-cluster-vars = %v, want the flux-system data %v", got, vars)
	}
	if got, want := vars["JAZO_OPERATOR_IMAGE"], "k3d-jazo-registry:5000/jazo/operator:"+tag; got != want {
		t.Errorf("JAZO_OPERATOR_IMAGE = %q, want %q", got, want)
	}
}

func TestRun_pushesAPIImageAfterTheOperatorImage(t *testing.T) {
	h := newHarness(t)
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	tag := "v0.1.0"
	op, api := -1, -1
	for i, c := range h.rec.calls {
		switch c {
		case "pushImage localhost:5111/jazo/operator:" + tag:
			op = i
		case "pushImage localhost:5111/jazo/api:" + tag:
			api = i
		}
	}
	if op < 0 || api < op {
		t.Fatalf("the API image must be pushed after the operator image (operator at %d, api at %d): %v", op, api, h.rec.calls)
	}
	if n := countPrefix(h.rec.calls, "kube.NodeArchitecture"); n != 1 {
		t.Errorf("NodeArchitecture asked %d times, want once", n)
	}
	img := h.pushed["localhost:5111/jazo/api:"+tag]
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if cf.Architecture != "arm64" || cf.OS != "linux" || len(cf.Config.Entrypoint) != 1 || cf.Config.Entrypoint[0] != "/jazo-api" {
		t.Errorf("API image = %s/%s entrypoint %v, want linux/arm64 /jazo-api", cf.OS, cf.Architecture, cf.Config.Entrypoint)
	}
	d, _ := img.Digest()
	if !strings.Contains(h.out.String(), "localhost:5111/jazo/api@"+d.String()) {
		t.Errorf("output lacks the API digest:\n%s", h.out)
	}
	// The artifact names both images: a new API gives a new artifact digest.
	if got := h.meta.Annotations["ai.jazo.api.digest"]; got != d.String() {
		t.Errorf("artifact annotation ai.jazo.api.digest = %q, want %s", got, d)
	}
	if got, want := h.kube.configMaps["flux-system/jazo-cluster-vars"]["JAZO_API_IMAGE"], "k3d-jazo-registry:5000/jazo/api:"+tag; got != want {
		t.Errorf("JAZO_API_IMAGE = %q, want %q", got, want)
	}
}

func TestRun_failsClearlyWithoutEmbeddedAPIBinary(t *testing.T) {
	h := newHarness(t)
	const msg = "jazo-api binary for linux/arm64 is not embedded: run make build-api"
	h.inst.Deps.APIBinary = func(string) ([]byte, error) { return nil, errors.New(msg) }
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 5/9") || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err = %v", err)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "push ") || c == "kube.EnsureSecrets" {
			t.Errorf("unexpected call %q after the missing API binary", c)
		}
	}
}

func countPrefix(calls []string, prefix string) int {
	n := 0
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestRun_failsClearlyWithoutEmbeddedBinary(t *testing.T) {
	h := newHarness(t)
	const msg = "operator binary for linux/arm64 is not embedded: run make build-operator"
	h.inst.Deps.OperatorBinary = func(string) ([]byte, error) { return nil, errors.New(msg) }
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 5/9") || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err = %v", err)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "pushImage") || strings.HasPrefix(c, "push ") || c == "kube.EnsureSecrets" {
			t.Errorf("unexpected call %q after the missing binary", c)
		}
	}
}

func TestRun_skipsRegistryAndCluster_whenExisting(t *testing.T) {
	h := newHarness(t)
	h.k3d.registryExists, h.k3d.cluster = true, true
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "k3d.Create") {
			t.Errorf("unexpected call %q", c)
		}
	}
	if !contains(h.rec.calls, "k3d.WriteKubeconfig jazo") {
		t.Errorf("kubeconfig not written for existing cluster: %v", h.rec.calls)
	}
}

func TestRun_toleratesBusyPorts_whenClusterExists(t *testing.T) {
	h := newHarness(t)
	h.k3d.registryExists, h.k3d.cluster = true, true
	h.inst.Deps.Preflight = func(context.Context) ([]preflight.Result, bool) {
		return []preflight.Result{{Name: "docker", OK: true}, {Name: "port-https", Message: "port 8443 occupé"}}, false
	}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
}

// lowDiskPreflight is what a re-run reports on a host where the first install
// used the free space: busy ports and less disk than a first install needs.
func lowDiskPreflight(rerunOK bool) func(context.Context) ([]preflight.Result, bool) {
	return func(context.Context) ([]preflight.Result, bool) {
		return []preflight.Result{
			{Name: "docker", OK: true},
			{Name: "port-https", Message: "port 8443 occupé"},
			{Name: "disk-free", Message: "19.8 Gio libres (20 Gio requis)", Fix: "Libérez de l'espace", RerunOK: rerunOK},
		}, false
	}
}

func TestRun_toleratesLowDisk_whenClusterExists(t *testing.T) {
	h := newHarness(t)
	h.k3d.registryExists, h.k3d.cluster = true, true
	h.inst.Deps.Preflight = lowDiskPreflight(true)
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	out := h.out.String()
	if !strings.Contains(out, "! disk-free        19.8 Gio libres (20 Gio requis) — accepté : le cluster jazo existe déjà") {
		t.Errorf("low disk not rendered as an accepted warning:\n%s", out)
	}
	if strings.Contains(out, "✘") || strings.Contains(out, "Libérez de l'espace") {
		t.Errorf("accepted preflight still shows a failure or its fix:\n%s", out)
	}
}

func TestRun_stopsOnLowDisk_onFirstInstall(t *testing.T) {
	h := newHarness(t)
	h.inst.Deps.Preflight = lowDiskPreflight(true)
	if _, err := h.inst.Run(context.Background()); err == nil {
		t.Fatalf("Run succeeded with too little disk for a first install:\n%s", h.out)
	}
	if !strings.Contains(h.out.String(), "✘ disk-free") {
		t.Errorf("failed disk check not rendered:\n%s", h.out)
	}
}

func TestRun_stopsOnDiskBelowRerunMinimum_whenClusterExists(t *testing.T) {
	h := newHarness(t)
	h.k3d.registryExists, h.k3d.cluster = true, true
	h.inst.Deps.Preflight = lowDiskPreflight(false)
	if _, err := h.inst.Run(context.Background()); err == nil {
		t.Fatalf("Run succeeded with a disk check that a re-run does not accept:\n%s", h.out)
	}
	if !strings.Contains(h.out.String(), "Libérez de l'espace") {
		t.Errorf("fix not rendered:\n%s", h.out)
	}
}

func TestRun_stopsOnPreflightFailure(t *testing.T) {
	h := newHarness(t)
	h.inst.Deps.Preflight = func(context.Context) ([]preflight.Result, bool) {
		h.rec.add("preflight")
		return []preflight.Result{{Name: "docker-memory", Message: "4 Go", Fix: "Augmentez la mémoire"}}, false
	}
	_, err := h.inst.Run(context.Background())
	if err == nil {
		t.Fatal("Run succeeded despite preflight failure")
	}
	if !reflect.DeepEqual(h.rec.calls, []string{"preflight"}) {
		t.Errorf("calls after failed preflight: %v", h.rec.calls)
	}
	if !strings.Contains(h.out.String(), "Augmentez la mémoire") {
		t.Errorf("preflight results not rendered:\n%s", h.out)
	}
}

func TestRun_createsDefaultTenantAndAdminKeyViaCRDs(t *testing.T) {
	h := newHarness(t)
	st, err := h.inst.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}

	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	tn := tenants[0]
	if tn["apiVersion"] != "jazo.ai/v1alpha1" || nested(tn, "metadata", "name") != "default" {
		t.Errorf("Tenant = %v", tn)
	}
	if _, ok := tn["status"]; ok {
		t.Errorf("Tenant manifest carries a status: %v", tn)
	}
	if c := nested(tn, "spec", "chat"); c != nil {
		t.Errorf("default Tenant: spec.chat %v, want none (the chat has a tenant of its own, ADR 0007)", c)
	}
	// The single Open WebUI connection uses the key of a dedicated tenant.
	ct := tenants[1]
	if nested(ct, "metadata", "name") != "chat" || nested(ct, "spec", "chat", "enabled") != true {
		t.Errorf("chat Tenant = %v, want name chat with spec.chat.enabled", ct)
	}
	if got, want := nested(ct, "spec", "allowedModels"), nested(tn, "spec", "allowedModels"); !reflect.DeepEqual(got, want) {
		t.Errorf("chat Tenant: allowedModels %v, want the shared models %v", got, want)
	}
	if got := nested(tn, "spec", "displayName"); got != "Locataire par défaut" {
		t.Errorf("displayName = %v", got)
	}
	if got := nested(tn, "spec", "tokenQuotaPerMonth"); got != nil && got != float64(0) {
		t.Errorf("tokenQuotaPerMonth = %v, want 0 (unlimited)", got)
	}
	if got, want := nested(tn, "spec", "allowedModels"), []any{"chat-default", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
		t.Errorf("allowedModels = %v, want %v (shared models of the staged tree)", got, want)
	}

	keys := h.kube.appliedKind("ApiKey")
	if len(keys) != 1 {
		t.Fatalf("applied ApiKeys = %v", keys)
	}
	ak := keys[0]
	if nested(ak, "metadata", "namespace") != "tenant-default" || nested(ak, "metadata", "name") != "default-admin" ||
		nested(ak, "spec", "name") != "default-admin" {
		t.Errorf("ApiKey = %v", ak)
	}
	if got := nested(ak, "spec", "models"); got != nil {
		t.Errorf("ApiKey spec.models = %v, want unset (tenant allowedModels)", got)
	}

	keyPath := filepath.Join(h.dir, "admin.key")
	if got, err := os.ReadFile(keyPath); err != nil || string(got) != "sk-admin" {
		t.Fatalf("admin.key = %q, %v", got, err)
	}
	if fi, _ := os.Stat(keyPath); fi.Mode().Perm() != 0o600 {
		t.Errorf("admin.key mode = %v", fi.Mode().Perm())
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Tenant != "default" || st.Tenant != "default" {
		t.Errorf("state Tenant = %q / %q", saved.Tenant, st.Tenant)
	}
	if strings.Count(h.out.String(), "sk-admin") != 0 {
		t.Errorf("the key value is printed:\n%s", h.out)
	}
}

func TestRun_reusesValidAdminKey(t *testing.T) {
	h := newHarness(t)
	h.kube.apiKeyExists = true
	h.llm.validKeys["sk-existing"] = true
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-existing\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if !contains(h.rec.calls, "litellm.Models sk-existing") {
		t.Errorf("existing key not validated: %v", h.rec.calls)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "kube.Delete") {
			t.Errorf("unexpected call %q although admin.key is valid", c)
		}
	}
	if !contains(h.rec.calls, "kube.Apply Tenant/default") {
		t.Errorf("Tenant not applied: %v", h.rec.calls)
	}
	if got, _ := os.ReadFile(keyPath); string(got) != "sk-existing\n" {
		t.Errorf("admin.key overwritten: %q", got)
	}
	if !strings.Contains(h.out.String(), "clé d'administration existante conservée") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestRun_rewritesMissingAdminKeyFromSecret(t *testing.T) {
	h := newHarness(t)
	h.kube.adminSecret, h.kube.apiKeyExists = "sk-in-secret", true
	h.llm.validKeys["sk-in-secret"] = true
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "kube.Delete") {
			t.Errorf("unexpected call %q: the Secret already holds the key", c)
		}
	}
	if len(h.kube.issued) != 0 {
		t.Errorf("keys issued: %v", h.kube.issued)
	}
	if got, _ := os.ReadFile(filepath.Join(h.dir, "admin.key")); string(got) != "sk-in-secret" {
		t.Errorf("admin.key = %q, want the Secret value", got)
	}
	if !strings.Contains(h.out.String(), "clé d'administration relue depuis le Secret tenant-default/default-admin-apikey") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestRun_recreatesApiKeyWhenRejected(t *testing.T) {
	h := newHarness(t)
	// The cluster's LiteLLM database was recreated: neither the local file
	// nor the operator's Secret holds a key LiteLLM knows. The stale Secret
	// outlives the deleted ApiKey for a while (garbage collection): its value
	// must not be taken for the new key.
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-stale")); err != nil {
		t.Fatal(err)
	}
	h.kube.adminSecret, h.kube.apiKeyExists, h.kube.goneAfter = "sk-stale-secret", true, 1
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	var seq []string
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.Delete") || strings.HasPrefix(c, "kube.Exists") ||
			strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "litellm.Models") {
			seq = append(seq, c)
		}
	}
	want := []string{
		"litellm.Models sk-stale",
		"litellm.Models sk-stale-secret",
		"kube.Delete ApiKey/tenant-default/default-admin",
		"kube.Exists ApiKey/tenant-default/default-admin",
		"kube.Exists ApiKey/tenant-default/default-admin",
		"kube.Apply ApiKey/tenant-default/default-admin",
		"litellm.Models sk-admin",
	}
	if !reflect.DeepEqual(seq, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(seq, "\n"), strings.Join(want, "\n"))
	}
	if got, _ := os.ReadFile(keyPath); string(got) != "sk-admin" {
		t.Errorf("admin.key = %q, want the new key", got)
	}
	if !strings.Contains(h.out.String(), "clé refusée par LiteLLM : régénérée") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestRun_prefersSecretWhenLocalKeyRejected(t *testing.T) {
	h := newHarness(t)
	// The operator reissued the key (LiteLLM had lost it): admin.key is stale,
	// the Secret is current. No ApiKey churn is needed.
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-stale")); err != nil {
		t.Fatal(err)
	}
	h.kube.adminSecret, h.kube.apiKeyExists = "sk-reissued", true
	h.llm.validKeys["sk-reissued"] = true
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "kube.Apply ApiKey") || strings.HasPrefix(c, "kube.Delete") {
			t.Errorf("unexpected call %q: the Secret holds a valid key", c)
		}
	}
	if got, _ := os.ReadFile(keyPath); string(got) != "sk-reissued" {
		t.Errorf("admin.key = %q, want the Secret value", got)
	}
	if !strings.Contains(h.out.String(), "clé locale refusée par LiteLLM : relue depuis le Secret tenant-default/default-admin-apikey") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestRun_timesOutWhenSecretNeverAppears(t *testing.T) {
	h := newHarness(t)
	h.kube.neverIssue = true
	h.inst.Deps.KeyWait = KeyWait{Interval: time.Millisecond, SecretTimeout: 20 * time.Millisecond}
	_, err := h.inst.Run(context.Background())
	const msg = "l'opérateur n'a pas produit la clé d'administration ; consultez `kubectl -n jazo-product logs deploy/jazo-operator`"
	if err == nil || !strings.Contains(err.Error(), "étape 9/9") || !strings.HasSuffix(err.Error(), msg) {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(filepath.Join(h.dir, "admin.key")); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("admin.key written despite the timeout: %v", serr)
	}
}

func TestRun_failsWithoutSharedModels(t *testing.T) {
	h := newHarness(t)
	src := h.inst.Source.(fstest.MapFS)
	delete(src, "platform-core/models/local/qwen2-5-0-5b.yaml")
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "aucun ModelDeployment partagé") {
		t.Fatalf("err = %v", err)
	}
}

func TestSharedModels_sortsAndDedupes(t *testing.T) {
	tree := fstest.MapFS{"models/local/m.yaml": {Data: []byte(`apiVersion: jazo.ai/v1alpha1
kind: ModelDeployment
metadata: {name: b, namespace: jazo-models}
spec: {model: zeta, aliases: [chat-default, alpha]}
---
apiVersion: jazo.ai/v1alpha1
kind: ModelDeployment
metadata: {name: a, namespace: jazo-models}
spec: {model: alpha}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: jazo-models}
`)}}
	got, err := sharedModels(tree, "local")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"alpha", "chat-default", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sharedModels = %v, want %v", got, want)
	}
}

// The committed tree shares the embedding model of the chat RAG: the default
// tenant may call embed-default (and bge-m3) in both profiles.
func TestSharedModels_committedTreeIncludesEmbeddings(t *testing.T) {
	for _, profile := range []string{"local", "cloud"} {
		got, err := sharedModels(os.DirFS("../../platform-core"), profile)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"bge-m3", "chat-default", "embed-default", "qwen2.5-0.5b-instruct"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sharedModels = %v, want %v", profile, got, want)
		}
	}
}

// TestNames_matchOperator guards the names the installer hard-codes (to keep
// the operator out of the CLI binary) against the operator's constants.
func TestNames_matchOperator(t *testing.T) {
	if got, want := tenantNamespace(defaultTenant), common.TenantNamespace(defaultTenant); got != want {
		t.Errorf("tenant namespace %q, operator %q", got, want)
	}
	if got, want := adminSecretName, apikey.SecretName(adminKeyName); got != want {
		t.Errorf("secret name %q, operator %q", got, want)
	}
	if apiKeySecretKey != apikey.SecretKey {
		t.Errorf("secret key %q, operator %q", apiKeySecretKey, apikey.SecretKey)
	}
}

// nested follows map keys in a decoded manifest.
func nested(obj map[string]any, keys ...string) any {
	var v any = obj
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// pollingFlux keeps the models Kustomization Progressing and calls OnPoll
// until it returns an error (or gives up after many polls). The operator
// Kustomization is at an older revision for the first operatorLag polls,
// then Ready at the published one.
type pollingFlux struct {
	*fakeFlux
	polls       int
	operatorLag int
}

func (p *pollingFlux) WaitReady(_ context.Context, _ kubeAPI, o flux.WaitOptions) error {
	models := flux.Status{Kind: "Kustomization", Namespace: "flux-system", Name: "models", Reason: "Progressing"}
	for p.polls = 1; p.polls <= 1000; p.polls++ {
		operator := flux.Status{Kind: "Kustomization", Namespace: "flux-system", Name: "product-operator", Ready: true, Revision: o.Revision}
		if p.polls <= p.operatorLag {
			operator.Revision = "old@sha256:0"
		}
		if err := o.OnPoll([]flux.Status{models, operator}); err != nil {
			return err
		}
	}
	return errors.New("timeout")
}

func TestRun_bootstrapRequestsAnImmediateReconcile(t *testing.T) {
	h := newHarness(t)
	ff := h.inst.Deps.Flux.(*fakeFlux)
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if len(ff.sources) != 1 {
		t.Fatalf("bootstrap sources = %+v", ff.sources)
	}
	at, err := time.Parse(time.RFC3339Nano, ff.sources[0].RequestedAt)
	if err != nil {
		t.Fatalf("RequestedAt %q: %v", ff.sources[0].RequestedAt, err)
	}
	// The harness clock starts at 1 700 000 000 s and advances 1 s per call.
	if start := time.Unix(1_700_000_000, 0); at.Before(start) || at.After(start.Add(time.Hour)) || at.Location() != time.UTC {
		t.Errorf("RequestedAt = %v, want a UTC time from Deps.Now", at)
	}
}

func TestRun_failsFast_onModelInitContainerFailure(t *testing.T) {
	h := newHarness(t)
	const msg = "allowInternet est désactivé et aucun miroir n'est configuré : impossible de télécharger le modèle"
	h.kube.initErr = &kube.InitFailure{Pod: "llamacpp-qwen-abc", Container: "fetch-model", Message: msg}
	pf := &pollingFlux{fakeFlux: &fakeFlux{r: h.rec}}
	h.inst.Deps.Flux = pf
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "modèle llamacpp-qwen-abc/fetch-model : "+msg) {
		t.Fatalf("err = %v", err)
	}
	// The harness clock advances 1 s per Now call: the pods are inspected only after 90 s.
	if pf.polls < 90 || pf.polls > 95 {
		t.Errorf("failed after %d polls, want just over 90", pf.polls)
	}
	if n := strings.Count(h.out.String(), "✘ modèle llamacpp-qwen-abc/fetch-model : "+msg); n != 1 {
		t.Errorf("failure printed %d times:\n%s", n, h.out)
	}
}

// On a re-run, the model pods of the previous operator keep the failure the
// new operator fixes: the pods are inspected only modelsGrace after the
// operator Kustomization is Ready at the published revision.
func TestRun_modelFailureWaitsForTheNewOperator(t *testing.T) {
	h := newHarness(t)
	h.kube.initErr = &kube.InitFailure{Pod: "old", Container: "fetch-model", Message: "curl: (6) Could not resolve host"}
	pf := &pollingFlux{fakeFlux: &fakeFlux{r: h.rec}, operatorLag: 200}
	h.inst.Deps.Flux = pf
	if _, err := h.inst.Run(context.Background()); err == nil {
		t.Fatal("Run succeeded, want the model failure")
	}
	if pf.polls < 290 || pf.polls > 295 {
		t.Errorf("failed after %d polls, want just over 200 + 90", pf.polls)
	}
}

func TestRun_reportsModelFailure_whenWaitFails(t *testing.T) {
	h := newHarness(t)
	h.kube.initErr = &kube.InitFailure{Pod: "p", Container: "fetch-model", Message: "boom-model"}
	h.inst.Deps.Flux = failingFlux{&fakeFlux{r: h.rec}}
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "modèle p/fetch-model : boom-model") {
		t.Fatalf("err = %v", err)
	}
	if n := strings.Count(h.out.String(), "✘ modèle p/fetch-model"); n != 1 {
		t.Errorf("failure printed %d times:\n%s", n, h.out)
	}
}

func TestRun_listErrorIsReportedAsProgress(t *testing.T) {
	h := newHarness(t)
	h.inst.Deps.Flux = listErrFlux{&fakeFlux{r: h.rec}}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(h.out.String(), "⚠ lecture des ressources Flux impossible, nouvel essai : connection refused") {
		t.Errorf("output:\n%s", h.out)
	}
}

type listErrFlux struct{ *fakeFlux }

func (l listErrFlux) WaitReady(ctx context.Context, k kubeAPI, o flux.WaitOptions) error {
	o.OnListError(errors.New("connection refused"))
	return l.fakeFlux.WaitReady(ctx, k, o)
}

func TestRun_reportsElapsedSeconds(t *testing.T) {
	h := newHarness(t)
	clk := &clock{t: time.Unix(1_700_000_000, 0)}
	calls := 0
	h.inst.Deps.Now = func() time.Time {
		calls++
		if calls == 1 {
			return clk.t
		}
		return clk.t.Add(11*time.Minute + 32*time.Second)
	}
	st, err := h.inst.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if st.InstallSeconds != 692 {
		t.Errorf("InstallSeconds = %v, want 692", st.InstallSeconds)
	}
	if !st.InstalledAt.Equal(clk.t) {
		t.Errorf("InstalledAt = %v", st.InstalledAt)
	}
	if !strings.Contains(h.out.String(), "Installation terminée en 11m32s") {
		t.Errorf("summary lacks duration:\n%s", h.out)
	}
	if !strings.Contains(h.out.String(), "[9/9] Locataire par défaut et clé d'administration") || !strings.Contains(h.out.String(), "(11:32)") {
		t.Errorf("step lines lack elapsed time:\n%s", h.out)
	}
}

func TestTag(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct{ cfgVersion, binary, want string }{
		{"", "v0.1.0", "v0.1.0"},
		{"v0.2.0", "v0.1.0", "v0.2.0"},
		{"", "dev", "dev-1700000000"},
		{"", "43a520a-dirty", "dev-1700000000"},
	} {
		if got := tag(tc.cfgVersion, tc.binary, now); got != tc.want {
			t.Errorf("tag(%q, %q) = %q, want %q", tc.cfgVersion, tc.binary, got, tc.want)
		}
	}
}

func TestRun_propagatesWaitError(t *testing.T) {
	h := newHarness(t)
	h.inst.Deps.Flux = failingFlux{&fakeFlux{r: h.rec}}
	if _, err := h.inst.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

type failingFlux struct{ *fakeFlux }

func (failingFlux) WaitReady(context.Context, kubeAPI, flux.WaitOptions) error {
	return errors.New("boom")
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestRun_keepsAllowedModelsAddedSinceInstall(t *testing.T) {
	h := newHarness(t)
	// `jazo model deploy` added mistral-7b to the default tenant after the first install.
	h.kube.tenantModels = []string{"chat-default", "mistral-7b"}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	want := []any{"chat-default", "mistral-7b", "qwen2.5-0.5b-instruct"}
	if got := nested(tenants[0], "spec", "allowedModels"); !reflect.DeepEqual(got, want) {
		t.Errorf("allowedModels = %v, want the union %v", got, want)
	}
	if got := nested(tenants[0], "spec", "tokenQuotaPerMonth"); got != nil {
		t.Errorf("tokenQuotaPerMonth = %v, want it left out (untouched)", got)
	}
	if !strings.Contains(h.out.String(), "modèles autorisés chat-default, mistral-7b, qwen2.5-0.5b-instruct") {
		t.Errorf("output:\n%s", h.out)
	}
}

// A second `jazo install` does not offer again a shared model the
// administrator removed by hand (the annotation lists it as offered).
func TestRun_removedSharedModelIsNotImposedAgain(t *testing.T) {
	h := newHarness(t)
	h.kube.tenantModels = []string{"chat-default", "mistral-7b"}
	h.kube.offered = map[string]string{"default": "chat-default,qwen2.5-0.5b-instruct"}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	tenants := h.kube.appliedKind("Tenant")
	if len(tenants) != 2 {
		t.Fatalf("applied Tenants = %v", tenants)
	}
	if got, want := nested(tenants[0], "spec", "allowedModels"), []any{"chat-default", "mistral-7b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("allowedModels = %v, want %v (the removed shared model stays removed)", got, want)
	}
}

func TestRun_goneTimeoutShowsLastExistsError(t *testing.T) {
	h := newHarness(t)
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-stale")); err != nil {
		t.Fatal(err)
	}
	h.kube.adminSecret, h.kube.apiKeyExists = "sk-stale-secret", true
	h.kube.existsErr = errors.New("connection refused")
	h.inst.Deps.KeyWait = KeyWait{Interval: time.Millisecond, GoneTimeout: 20 * time.Millisecond}
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "existe peut-être encore après 20ms") ||
		!strings.Contains(err.Error(), "dernière erreur : connection refused") {
		t.Fatalf("err = %v", err)
	}
}

func TestRun_ignoresSecretOfApiKeyBeingDeleted(t *testing.T) {
	h := newHarness(t)
	// admin.key is stale and the ApiKey is being deleted: its Secret still
	// holds a key LiteLLM accepts for now, but the finalizer is revoking it.
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-stale")); err != nil {
		t.Fatal(err)
	}
	h.kube.adminSecret, h.kube.apiKeyExists, h.kube.apiKeyDeleting, h.kube.goneAfter = "sk-dying", true, true, 1
	h.llm.validKeys["sk-dying"] = true
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if contains(h.rec.calls, "litellm.Models sk-dying") {
		t.Errorf("the key of the ApiKey being deleted was checked: %v", h.rec.calls)
	}
	if !contains(h.rec.calls, "kube.Apply ApiKey/tenant-default/default-admin") {
		t.Errorf("ApiKey not recreated: %v", h.rec.calls)
	}
	if got, _ := os.ReadFile(keyPath); string(got) != "sk-admin" {
		t.Errorf("admin.key = %q, want the newly issued key", got)
	}
}

func TestRun_keepsUpgradeHistoryAndRecordsConfig(t *testing.T) {
	h := newHarness(t)
	prev := []state.UpgradeRecord{{From: "a@sha256:1", To: "b@sha256:2", At: time.Unix(1_600_000_000, 0).UTC(), Duration: time.Minute}}
	if err := state.Save(&state.Cluster{Name: "jazo", Upgrades: prev}); err != nil {
		t.Fatal(err)
	}
	h.inst.Cfg.AllowInternet = false
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	saved, err := state.Load("jazo")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Upgrades, prev) {
		t.Errorf("Upgrades = %+v, want the previous history %+v", saved.Upgrades, prev)
	}
	if saved.Config == nil || saved.Config.AllowInternet || saved.Config.Registry.Port != 5111 {
		t.Errorf("Config = %+v, want the install configuration", saved.Config)
	}
}

func TestRun_surfacesUnreadableState(t *testing.T) {
	h := newHarness(t)
	if err := state.WriteSecretFile(filepath.Join(h.dir, "cluster.yaml"), []byte("upgrades: [")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.inst.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "cluster.yaml") {
		t.Fatalf("err = %v", err)
	}
	if len(h.rec.calls) != 0 {
		t.Errorf("calls despite the unreadable state: %v", h.rec.calls)
	}
}

func TestRun_replacesJ1AdminKey(t *testing.T) {
	h := newHarness(t)
	// A J1 cluster: admin.key holds a valid key generated with the master
	// key (alias default-admin), and no ApiKey CR manages it.
	h.llm.validKeys["sk-j1"] = true
	keyPath := filepath.Join(h.dir, "admin.key")
	if err := state.WriteSecretFile(keyPath, []byte("sk-j1\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if len(h.kube.appliedKind("ApiKey")) != 1 {
		t.Errorf("applied ApiKeys = %v, want the managed default-admin", h.kube.appliedKind("ApiKey"))
	}
	if got, _ := os.ReadFile(keyPath); string(got) != "sk-admin" {
		t.Errorf("admin.key = %q, want the managed key", got)
	}
	if !strings.Contains(h.out.String(), "clé J1 remplacée par la clé gérée default-admin") {
		t.Errorf("output:\n%s", h.out)
	}
	// The J1 key is revoked with the master key, by its exact alias only.
	var deletes []string
	for _, c := range h.rec.calls {
		if strings.HasPrefix(c, "litellm.DeleteKeyByAlias") {
			deletes = append(deletes, c)
		}
	}
	if want := []string{"litellm.DeleteKeyByAlias default-admin CA-PEM"}; !reflect.DeepEqual(deletes, want) {
		t.Errorf("revocations = %v, want %v", deletes, want)
	}
	if strings.Contains(h.out.String(), "sk-") {
		t.Errorf("a key value is printed:\n%s", h.out)
	}
}

func TestRun_J1KeyRevocationFailureIsNotFatal(t *testing.T) {
	h := newHarness(t)
	h.llm.validKeys["sk-j1"] = true
	h.llm.deleteErr = &litellm.StatusError{Method: "POST", Path: "/key/delete", Status: 500, Body: "boom"}
	if err := state.WriteSecretFile(filepath.Join(h.dir, "admin.key"), []byte("sk-j1")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if !strings.Contains(h.out.String(), "révocation de l'ancienne clé J1 (alias default-admin) impossible") {
		t.Errorf("output:\n%s", h.out)
	}
}

func TestRun_waitsForDefaultTenantReady(t *testing.T) {
	h := newHarness(t)
	h.kube.tenantNotReady = true
	h.inst.Deps.KeyWait = KeyWait{Interval: time.Millisecond, TenantTimeout: 20 * time.Millisecond}
	_, err := h.inst.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "étape 9/9") ||
		!strings.Contains(err.Error(), "le locataire default n'est pas prêt après 20ms (LiteLLMUnavailable : LiteLLM admin API unavailable; retrying)") ||
		!strings.HasSuffix(err.Error(), operatorLogs) {
		t.Fatalf("err = %v", err)
	}
	if n := len(h.kube.appliedKind("ApiKey")); n != 0 {
		t.Errorf("ApiKey applied %d times before the tenant is Ready", n)
	}
}

// The operator runs the LiteLLM team and the quota before the Keycloak group:
// a tenant stuck on KeycloakUnavailable can still get its key.
func TestRun_acceptsDefaultTenantWithoutKeycloak(t *testing.T) {
	h := newHarness(t)
	h.kube.tenantNotReady, h.kube.tenantReason = true, "KeycloakUnavailable"
	h.inst.Deps.KeyWait = KeyWait{Interval: time.Millisecond, TenantTimeout: time.Second}
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	if !strings.Contains(h.out.String(), "⚠ locataire default sans groupe Keycloak (Keycloak indisponible)") {
		t.Errorf("output lacks the Keycloak warning:\n%s", h.out)
	}
	if got, _ := os.ReadFile(filepath.Join(h.dir, "admin.key")); string(got) != "sk-admin" {
		t.Errorf("admin.key = %q, want the issued key", got)
	}
}
