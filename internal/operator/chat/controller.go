// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package chat reconciles the connection of the chat interface (Open WebUI)
// to LiteLLM: the ApiKey "chat" of the chat tenant, exported to jazo-chat,
// and the Secret jazo-chat/openwebui-connections that Open WebUI loads as
// environment (OPENAI_API_BASE_URLS, OPENAI_API_KEYS, OPENAI_API_CONFIGS,
// RAG_OPENAI_API_KEY). Open WebUI v0.13 cannot restrict a connection to the
// Keycloak groups of a tenant declaratively (ADR 0007): a single connection
// is published, with the key of one tenant (spec.chat.enabled).
//
// The same Secret carries TOOL_SERVER_CONNECTIONS, the MCP tool servers of
// the ConfigMap jazo-chat/chat-tool-servers with their tokens (Secret
// jazo-chat/chat-tool-tokens, or the operator's own token for jazo-platform):
// a change of either rolls Open WebUI through the same hash (ADR 0008).
package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/chattools"
	"jazo.ai/platform/internal/operator/common"
)

const (
	// Namespace is the namespace of Open WebUI (created by infra-controllers).
	Namespace = "jazo-chat"
	// ConnectionsSecret is the Secret of Namespace loaded by Open WebUI as environment.
	ConnectionsSecret = "openwebui-connections"
	// Deployment is the Open WebUI Deployment of Namespace (HelmRelease open-webui).
	Deployment = "open-webui"
	// HashAnnotation is set on the pod template of Deployment to the SHA-256
	// of the data of ConnectionsSecret: a change rolls the pods, which read
	// their environment at start only.
	HashAnnotation = "jazo.ai/connections-hash"
	// KeyName is the ApiKey issued in the namespace of the chat tenant.
	KeyName = "chat"
	// LabelChat marks the ApiKeys this reconciler manages.
	LabelChat = "jazo.ai/chat"
	// DefaultLiteLLMURL is the OpenAI-compatible base URL of LiteLLM seen from Open WebUI.
	DefaultLiteLLMURL = "http://litellm.jazo-gateway.svc:4000/v1"
	// CustomerHeader carries the e-mail of the Open WebUI user to LiteLLM
	// (end-user spend and audit); {{USER_EMAIL}} is an Open WebUI placeholder.
	CustomerHeader = "x-litellm-customer-id"

	// EnvBaseURLs is the key of ConnectionsSecret holding the LiteLLM base URL.
	EnvBaseURLs = "OPENAI_API_BASE_URLS"
	// EnvKeys is the key of ConnectionsSecret holding the LiteLLM key.
	EnvKeys = "OPENAI_API_KEYS"
	// EnvConfigs is the key of ConnectionsSecret holding the connection settings (JSON).
	EnvConfigs = "OPENAI_API_CONFIGS"
	// EnvRAGKey is the key of ConnectionsSecret holding the key of the RAG embeddings.
	EnvRAGKey = "RAG_OPENAI_API_KEY"

	// The ApiKey reconciler names and labels (internal/operator/apikey),
	// repeated to keep the reconcilers independent; the envtests tie them.
	apiKeySecretKey   = "api-key"
	labelApiKey       = "jazo.ai/apikey" //nolint:revive // kind name fixed by the CRD contract
	labelExportedFrom = "jazo.ai/exported-from"
)

// CopyName returns the Secret of Namespace receiving the key of the ApiKey
// chat of tenant (ApiKey.spec.exportTo).
func CopyName(tenant string) string { return tenant + "-chat-key" }

// request is the single reconcile request: there is one connection Secret.
var request = reconcile.Request{NamespacedName: types.NamespacedName{Namespace: Namespace, Name: ConnectionsSecret}}

// Reconciler maintains the ApiKey chat of the chat tenant and the Open WebUI connection Secret.
type Reconciler struct {
	Client client.Client
	// Catalog tells the embedding models (task embed) apart: they are hidden
	// from the chat model list.
	Catalog catalog.Catalog
	// Recorder emits the Tenant events of the chat connection.
	Recorder events.EventRecorder
	// LiteLLMURL is the base URL Open WebUI calls; empty means DefaultLiteLLMURL.
	LiteLLMURL string
	// RetryAfter is the requeue delay while the tenant namespace is missing;
	// zero means 30 s.
	RetryAfter time.Duration
	// PlatformToken is the bearer token of the operator's MCP server,
	// attached to the tool server whose URL is chattools.PlatformURL only;
	// empty leaves that tool server disabled.
	PlatformToken string

	// ignored maps each tenant told ChatTenantIgnored to the tenant then
	// holding the connection: the event is emitted on a change only, not at
	// every reconcile (after a restart of the operator, once again).
	mu      sync.Mutex
	ignored map[string]string
}

// SetupWithManager registers r with mgr. Every watched change maps to the
// single request; status-only writes (quota usage) are filtered out.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	one := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{request}
	})
	inChat := predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetNamespace() == Namespace })
	return ctrl.NewControllerManagedBy(mgr).
		Named("chatconnections").
		// The namespace event of the initial list starts the first reconcile,
		// before any tenant exists: Open WebUI needs the Secret to start.
		Watches(&corev1.Namespace{}, one, builder.WithPredicates(
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == Namespace }))).
		Watches(&v1alpha1.Tenant{}, one, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.ModelDeployment{}, one, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha1.ApiKey{}, one, builder.WithPredicates(
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetLabels()[LabelChat] == "true" }))).
		// The key copy, the tool tokens, and the connection Secret itself
		// (restored if edited).
		Watches(&corev1.Secret{}, one, builder.WithPredicates(inChat)).
		// The tool servers (the manager caches the ConfigMaps of jazo-chat only).
		Watches(&corev1.ConfigMap{}, one, builder.WithPredicates(inChat,
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == chattools.ConfigMap }))).
		// A Deployment recreated by Helm has lost the hash annotation.
		Watches(&appsv1.Deployment{}, one, builder.WithPredicates(inChat,
			predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == Deployment }))).
		Complete(r)
}

// Reconcile implements reconcile.Reconciler: pick the chat tenant, keep its
// ApiKey chat (and only its), write the connection Secret from the exported
// key, then stamp its hash on the Open WebUI pod template.
func (r *Reconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	var ns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: Namespace}, &ns); err != nil {
		// Missing: the namespace watch brings the next reconcile.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ns.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	var tenants v1alpha1.TenantList
	if err := r.Client.List(ctx, &tenants); err != nil {
		return ctrl.Result{}, fmt.Errorf("list tenants: %w", err)
	}
	chosen, ignored := chatTenant(tenants.Items)
	r.reportIgnored(chosen, ignored)
	res, err := r.syncKeys(ctx, chosen)
	if err != nil {
		return ctrl.Result{}, err
	}

	conn := connection{BaseURL: r.liteLLMURL()}
	if chosen != nil {
		conn.Tenant = chosen.Name
		if conn.Key, err = r.exportedKey(ctx, chosen.Name); err != nil {
			return ctrl.Result{}, err
		}
		embed, err := r.embeddingNames(ctx)
		if err != nil {
			return ctrl.Result{}, err
		}
		conn.Models = chatModels(chosen.Spec.AllowedModels, embed)
	}
	tools, problems, err := r.toolServers(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	data, err := conn.secretData()
	if err != nil {
		return ctrl.Result{}, err
	}
	data[chattools.EnvConnections] = tools
	changed, err := r.writeSecret(ctx, data)
	if err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		for _, p := range problems {
			logf.FromContext(ctx).Info("tool server not published as declared", "problem", p)
		}
	}
	if changed && chosen != nil {
		r.Recorder.Eventf(chosen, nil, corev1.EventTypeNormal, v1alpha1.ReasonChatConnectionUpdated, "Chat",
			"Open WebUI connection %s/%s: %s", Namespace, ConnectionsSecret, conn.describe())
	}
	if err := r.stampDeployment(ctx, Hash(data)); err != nil {
		return ctrl.Result{}, err
	}
	return res, nil
}

// chatTenant returns the tenant whose key the chat uses, the oldest of those
// enabling it (then by name), and the other ones. Deleting tenants are skipped.
func chatTenant(items []v1alpha1.Tenant) (*v1alpha1.Tenant, []*v1alpha1.Tenant) {
	var enabled []*v1alpha1.Tenant
	for i := range items {
		tn := &items[i]
		if tn.DeletionTimestamp.IsZero() && tn.Spec.Chat != nil && tn.Spec.Chat.Enabled {
			enabled = append(enabled, tn)
		}
	}
	if len(enabled) == 0 {
		return nil, nil
	}
	sort.Slice(enabled, func(i, j int) bool {
		a, b := enabled[i].CreationTimestamp, enabled[j].CreationTimestamp
		if !a.Equal(&b) {
			return a.Before(&b)
		}
		return enabled[i].Name < enabled[j].Name
	})
	return enabled[0], enabled[1:]
}

// reportIgnored emits ChatTenantIgnored on each tenant of ignored that was
// not ignored yet, or ignored in favour of another tenant, and forgets the
// tenants no longer ignored.
func (r *Reconciler) reportIgnored(chosen *v1alpha1.Tenant, ignored []*v1alpha1.Tenant) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := map[string]string{}
	for _, tn := range ignored {
		now[tn.Name] = chosen.Name
		if r.ignored[tn.Name] == chosen.Name {
			continue
		}
		r.Recorder.Eventf(tn, nil, corev1.EventTypeWarning, v1alpha1.ReasonChatTenantIgnored, "Chat",
			"spec.chat.enabled is ignored: tenant %s holds the single chat connection (ADR 0007)", chosen.Name)
	}
	r.ignored = now
}

// syncKeys applies the ApiKey chat of chosen (nil: none) and deletes the
// ApiKeys chat of any other tenant that this reconciler made (name chat,
// controlled by the Tenant of their namespace); their finalizer revokes the
// LiteLLM key and deletes the copy. Any other ApiKey, labelled or not, is
// left alone. A missing tenant namespace is retried after RetryAfter.
func (r *Reconciler) syncKeys(ctx context.Context, chosen *v1alpha1.Tenant) (ctrl.Result, error) {
	var keys v1alpha1.ApiKeyList
	if err := r.Client.List(ctx, &keys, client.MatchingLabels{LabelChat: "true"}); err != nil {
		return ctrl.Result{}, fmt.Errorf("list chat ApiKeys: %w", err)
	}
	for i := range keys.Items {
		k := &keys.Items[i]
		if !madeHere(k) || (chosen != nil && k.Namespace == common.TenantNamespace(chosen.Name)) {
			continue
		}
		if err := r.Client.Delete(ctx, k); client.IgnoreNotFound(err) != nil {
			return ctrl.Result{}, fmt.Errorf("delete ApiKey %s/%s: %w", k.Namespace, k.Name, err)
		}
		logf.FromContext(ctx).Info("chat ApiKey of a tenant no longer holding the chat deleted", "namespace", k.Namespace)
	}
	if chosen == nil {
		return ctrl.Result{}, nil
	}
	ns := common.TenantNamespace(chosen.Name)
	var tns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: ns}, &tns); err != nil {
		if apierrors.IsNotFound(err) {
			// The Tenant reconciler creates it: try again shortly.
			return ctrl.Result{RequeueAfter: r.retryAfter()}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get namespace %s: %w", ns, err)
	}
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(chatKey(chosen))
	if err != nil {
		return ctrl.Result{}, err
	}
	delete(u, "status")
	ac := client.ApplyConfigurationFromUnstructured(&unstructured.Unstructured{Object: u})
	if err := r.Client.Apply(ctx, ac, client.FieldOwner(common.FieldManager), client.ForceOwnership); err != nil {
		return ctrl.Result{}, fmt.Errorf("apply ApiKey %s/%s: %w", ns, KeyName, err)
	}
	return ctrl.Result{}, nil
}

// madeHere reports whether k is an ApiKey chat of this reconciler: named
// chat and controlled by the Tenant whose namespace holds it.
func madeHere(k *v1alpha1.ApiKey) bool {
	if k.Name != KeyName {
		return false
	}
	ref := metav1.GetControllerOf(k)
	return ref != nil && ref.Kind == "Tenant" && ref.APIVersion == v1alpha1.GroupVersion.String() &&
		common.TenantNamespace(ref.Name) == k.Namespace
}

// chatKey returns the ApiKey chat of tn: the tenant's allowed models (no
// spec.models), its Secret copied to jazo-chat. Owned by the Tenant.
func chatKey(tn *v1alpha1.Tenant) *v1alpha1.ApiKey {
	return &v1alpha1.ApiKey{
		TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "ApiKey"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: common.TenantNamespace(tn.Name),
			Name:      KeyName,
			Labels:    map[string]string{LabelChat: "true", common.LabelTenant: tn.Name},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(),
				Kind:       "Tenant",
				Name:       tn.Name,
				UID:        tn.UID,
				Controller: ptr.To(true),
			}},
		},
		Spec: v1alpha1.ApiKeySpec{
			Name:     "Open WebUI",
			ExportTo: []v1alpha1.SecretExport{{Namespace: Namespace, Name: CopyName(tn.Name)}},
		},
	}
}

// exportedKey returns the key of the copy of the ApiKey chat of tenant in
// jazo-chat, or "" while it is not exported yet. A Secret of that name that
// is not the operator's copy (labels) is never read.
func (r *Reconciler) exportedKey(ctx context.Context, tenant string) (string, error) {
	var s corev1.Secret
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: CopyName(tenant)}, &s)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get secret %s: %w", CopyName(tenant), err)
	}
	from := common.TenantNamespace(tenant)
	if s.Labels[labelExportedFrom] != from || s.Labels[labelApiKey] != from+"."+KeyName {
		logf.FromContext(ctx).Info("secret is not the copy of the chat ApiKey; ignored", "secret", CopyName(tenant))
		return "", nil
	}
	return string(s.Data[apiKeySecretKey]), nil
}

// toolServers renders TOOL_SERVER_CONNECTIONS from the ConfigMap of the
// tool servers and the Secret of their tokens (both optional) and returns
// the problems found (never a token). An unreadable ConfigMap publishes no
// tool server.
func (r *Reconciler) toolServers(ctx context.Context) ([]byte, []string, error) {
	var cm corev1.ConfigMap
	var servers []chattools.Server
	var problems []string
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: chattools.ConfigMap}, &cm)
	switch {
	case err == nil:
		if servers, err = chattools.Parse(cm.Data[chattools.ConfigMapKey]); err != nil {
			problems = append(problems, err.Error())
		}
	case !apierrors.IsNotFound(err):
		return nil, nil, fmt.Errorf("get configmap %s: %w", chattools.ConfigMap, err)
	}
	var tokens corev1.Secret
	err = r.Client.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: chattools.TokensSecret}, &tokens)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, nil, fmt.Errorf("get secret %s: %w", chattools.TokensSecret, err)
	}
	out, more := chattools.Render(servers, tokens.Data, r.PlatformToken)
	return out, append(problems, more...), nil
}

// embeddingNames returns the served names (model and aliases) of the
// ModelDeployments of an embedding model of the catalogue.
func (r *Reconciler) embeddingNames(ctx context.Context) (map[string]bool, error) {
	var mds v1alpha1.ModelDeploymentList
	if err := r.Client.List(ctx, &mds); err != nil {
		return nil, fmt.Errorf("list ModelDeployments: %w", err)
	}
	out := map[string]bool{}
	for _, md := range mds.Items {
		e, ok := r.Catalog.Get(md.Spec.Model)
		if !ok || e.Task != catalog.TaskEmbed {
			continue
		}
		out[md.Spec.Model] = true
		for _, a := range md.Spec.Aliases {
			out[a] = true
		}
	}
	return out, nil
}

// chatModels returns allowed without the embedding names, sorted and unique.
func chatModels(allowed []string, embed map[string]bool) []string {
	var out []string
	for _, m := range allowed {
		if !embed[m] {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// writeSecret creates or updates the connection Secret to hold data and
// reports whether it changed.
func (r *Reconciler) writeSecret(ctx context.Context, data map[string][]byte) (bool, error) {
	var s corev1.Secret
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: ConnectionsSecret}, &s)
	if apierrors.IsNotFound(err) {
		s = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: ConnectionsSecret,
				Labels: map[string]string{"app.kubernetes.io/managed-by": common.FieldManager}},
			Type: corev1.SecretTypeOpaque,
			Data: data,
		}
		if err := r.Client.Create(ctx, &s); err != nil {
			return false, fmt.Errorf("create secret %s: %w", ConnectionsSecret, err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get secret %s: %w", ConnectionsSecret, err)
	}
	if Hash(s.Data) == Hash(data) {
		return false, nil
	}
	s.Data = data
	if err := r.Client.Update(ctx, &s); err != nil {
		return false, fmt.Errorf("update secret %s: %w", ConnectionsSecret, err)
	}
	return true, nil
}

// stampDeployment sets HashAnnotation of the Open WebUI pod template to hash
// when it differs (a merge patch: the rest of the Deployment stays Helm's).
// The patch rolls the pods once; the Deployment event it causes finds the
// hash equal and patches nothing. A Deployment not created yet is left to
// its watch.
func (r *Reconciler) stampDeployment(ctx context.Context, hash string) error {
	var d appsv1.Deployment
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: Deployment}, &d)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get deployment %s: %w", Deployment, err)
	}
	if d.Spec.Template.Annotations[HashAnnotation] == hash {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"spec": map[string]any{"template": map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{HashAnnotation: hash}}}}})
	if err != nil {
		return err
	}
	if err := r.Client.Patch(ctx, &d, client.RawPatch(types.MergePatchType, patch),
		client.FieldOwner(common.FieldManager)); err != nil {
		return fmt.Errorf("annotate deployment %s: %w", Deployment, err)
	}
	logf.FromContext(ctx).Info("Open WebUI connection changed; rolling its pods", "deployment", Deployment)
	return nil
}

// Hash returns the hex SHA-256 of data, independent of the map order.
func Hash(data map[string][]byte) string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		_, _ = fmt.Fprintf(h, "%d:%s=%d:", len(k), k, len(data[k]))
		_, _ = h.Write(data[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Reconciler) liteLLMURL() string {
	if r.LiteLLMURL != "" {
		return r.LiteLLMURL
	}
	return DefaultLiteLLMURL
}

func (r *Reconciler) retryAfter() time.Duration {
	if r.RetryAfter > 0 {
		return r.RetryAfter
	}
	return 30 * time.Second
}

// connection is the single Open WebUI connection to LiteLLM.
type connection struct {
	BaseURL string
	// Tenant is the chat tenant, "" when none enables the chat.
	Tenant string
	// Key is the LiteLLM key of the ApiKey chat, "" until it is exported.
	Key string
	// Models are the chat models listed in Open WebUI (never the embeddings).
	Models []string
}

// apiConfig is one entry of OPENAI_API_CONFIGS (Open WebUI v0.13.3,
// routers/openai.py): model_ids replaces the /models call, prefix_id
// prefixes the model ids shown, headers are added to every request.
type apiConfig struct {
	Enable   bool              `json:"enable"`
	PrefixID string            `json:"prefix_id,omitempty"`
	ModelIDs []string          `json:"model_ids,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// ready reports whether the connection can be enabled: a key and at least
// one chat model (an empty model_ids would make Open WebUI list every model
// of the key, embeddings included).
func (c connection) ready() bool { return c.Key != "" && len(c.Models) > 0 }

// secretData returns the environment of Open WebUI for c. Until c is ready
// the connection is disabled: Open WebUI starts, lists no model and calls
// nothing (never the api.openai.com default).
func (c connection) secretData() (map[string][]byte, error) {
	cfg := apiConfig{}
	key := ""
	if c.ready() {
		key = c.Key
		cfg = apiConfig{
			Enable:   true,
			PrefixID: c.Tenant,
			ModelIDs: c.Models,
			Headers:  map[string]string{CustomerHeader: "{{USER_EMAIL}}"},
		}
	}
	configs, err := json.Marshal(map[string]apiConfig{"0": cfg})
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		EnvBaseURLs: []byte(c.BaseURL),
		EnvKeys:     []byte(key),
		EnvConfigs:  configs,
		// The RAG embeddings (embed-default) are imputed to the chat tenant.
		EnvRAGKey: []byte(key),
	}, nil
}

// describe summarises c for an event: never the key.
func (c connection) describe() string {
	switch {
	case c.Key == "":
		return "disabled, waiting for the key of ApiKey " + common.TenantNamespace(c.Tenant) + "/" + KeyName
	case len(c.Models) == 0:
		return "disabled, tenant " + c.Tenant + " allows no chat model"
	}
	return "key of ApiKey " + common.TenantNamespace(c.Tenant) + "/" + KeyName + ", models " + strings.Join(c.Models, ", ")
}
