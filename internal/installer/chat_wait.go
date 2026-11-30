// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Names of the Open WebUI connection, shared with the operator
// (internal/operator/chat; TestChatNames_matchOperator keeps them in step).
// They are repeated here to keep the operator code out of the CLI.
const (
	chatNamespace         = "jazo-chat"
	chatConnectionsSecret = "openwebui-connections"
	chatDeployment        = "open-webui"
	chatHashAnnotation    = "jazo.ai/connections-hash"
	chatKeysEnv           = "OPENAI_API_KEYS"

	// chatReadyTimeout bounds the wait for Open WebUI to be back with the key
	// of the Tenant chat: about a minute on an idle machine, 3 min 49 s on
	// the loaded Mac of the acceptance of November 2026.
	chatReadyTimeout = 6 * time.Minute
)

var (
	secretGVK     = corev1.SchemeGroupVersion.WithKind("Secret")
	deploymentGVK = appsv1.SchemeGroupVersion.WithKind("Deployment")
)

// tenantsKeyAndChat is step 9 of `jazo install`: the Tenants default and
// chat, the admin key, then the wait for the chat interface.
func (r *run) tenantsKeyAndChat(ctx context.Context) error {
	if err := r.defaultTenantAndAdminKey(ctx); err != nil {
		return err
	}
	return r.waitChat(ctx)
}

// waitChat waits for Open WebUI to serve with the key of the Tenant chat.
// Applying that Tenant makes the operator issue its key, write it to the
// connection Secret and stamp the Deployment, which replaces its pod
// (strategy Recreate): the chat answers 503 until the new pod is ready.
// Returning before that hands over a platform whose chat is down and that
// `jazo verify` refuses.
//
// A chat that is not back in time is a warning, not a failure: the platform
// is usable without it and `jazo verify` reports it. Only the end of ctx is
// an error.
func (r *run) waitChat(ctx context.Context) error {
	w := r.keyWait()
	var why string
	err := poll(ctx, w.Interval, w.ChatTimeout, func() (bool, error) {
		why = r.chatPending(ctx)
		return why == "", nil
	})
	switch {
	case errors.Is(err, errPollTimeout):
		r.printf("  ⚠ interface de chat pas encore disponible après %s (%s) : la plateforme est utilisable sans elle, « jazo verify » dit quand elle répond\n", w.ChatTimeout, why)
		return nil
	case err != nil:
		return err
	}
	r.printf("  Interface de chat : Open WebUI en service avec la clé du locataire %s\n", chatTenant)
	return nil
}

// chatPending reads the connection Secret and the Open WebUI Deployment and
// returns what the chat still waits for, "" when it is in service.
func (r *run) chatPending(ctx context.Context) string {
	secret, err := r.kube.GetObject(ctx, secretGVK, chatNamespace, chatConnectionsSecret)
	if err != nil {
		return err.Error()
	}
	// Without a key there is no rollout to look at yet.
	if secret == nil || connectionKeyMissing(secret) {
		return chatConnection(secret, nil)
	}
	deployment, err := r.kube.GetObject(ctx, deploymentGVK, chatNamespace, chatDeployment)
	if err != nil {
		return err.Error()
	}
	return chatConnection(secret, deployment)
}

// connectionKeyMissing reports whether the connection Secret holds no key
// yet (an unreadable Secret counts as such).
func connectionKeyMissing(secret *unstructured.Unstructured) bool {
	var s corev1.Secret
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(secret.Object, &s); err != nil {
		return true
	}
	return len(s.Data[chatKeysEnv]) == 0
}

// chatConnection returns what the chat interface still waits for, given the
// connection Secret and the Open WebUI Deployment (nil = absent), "" when
// Open WebUI serves with the key of the Tenant chat: the Secret holds a key,
// the pod template carries the hash of that Secret (the operator stamps it
// after each write, so an older hash is a rollout that has not started) and
// the rollout is over. It never returns the key.
func chatConnection(secret, deployment *unstructured.Unstructured) string {
	if secret == nil {
		return fmt.Sprintf("Secret %s/%s pas encore écrit par l'opérateur", chatNamespace, chatConnectionsSecret)
	}
	var s corev1.Secret
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(secret.Object, &s); err != nil {
		return fmt.Sprintf("Secret %s/%s illisible", chatNamespace, chatConnectionsSecret)
	}
	if len(s.Data[chatKeysEnv]) == 0 {
		return fmt.Sprintf("clé du locataire %s pas encore exportée vers Open WebUI", chatTenant)
	}
	if deployment == nil {
		return fmt.Sprintf("Deployment %s/%s absent", chatNamespace, chatDeployment)
	}
	var d appsv1.Deployment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(deployment.Object, &d); err != nil {
		return fmt.Sprintf("Deployment %s/%s illisible", chatNamespace, chatDeployment)
	}
	if d.Spec.Template.Annotations[chatHashAnnotation] != connectionsHash(s.Data) {
		return "Open WebUI pas encore redéployé avec la clé du locataire " + chatTenant
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	st := d.Status
	if st.ObservedGeneration < d.Generation || st.UpdatedReplicas < want || st.Replicas > st.UpdatedReplicas || st.AvailableReplicas < st.UpdatedReplicas || st.AvailableReplicas < 1 {
		return fmt.Sprintf("redéploiement d'Open WebUI en cours, %d/%d pod prêt", min(st.AvailableReplicas, st.UpdatedReplicas), max(want, 1))
	}
	return ""
}

// connectionsHash is the hash the operator stamps on the Open WebUI pod
// template for the connection Secret data (chat.Hash): the hex SHA-256 of
// the entries in key order, each as "<len>:<key>=<len>:<value>".
func connectionsHash(data map[string][]byte) string {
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
