// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

// Step 9: the default Tenant and its admin ApiKey, and the Tenant of the chat
// interface. The operator issues the LiteLLM key and writes it to a Secret;
// the installer copies it to admin.key and checks it against LiteLLM.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/litellm"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/state"
)

// Names shared with the operator (internal/operator/common and
// internal/operator/apikey; TestNames_matchOperator keeps them in step).
// They are repeated here to keep the operator code out of the CLI.
const (
	defaultTenant     = "default"
	tenantDisplayName = "Locataire par défaut"
	// chatTenant is the tenant whose key the chat interface (Open WebUI)
	// uses: Open WebUI cannot restrict a connection to the groups of a
	// tenant declaratively (ADR 0007), so the chat has a tenant of its own.
	chatTenant            = "chat"
	chatTenantDisplayName = "Interface de chat"
	adminKeyName          = product.AdminKeyName
	adminSecretName       = adminKeyName + "-apikey"
	apiKeySecretKey       = "api-key"

	keyPollInterval    = 2 * time.Second
	tenantReadyTimeout = 90 * time.Second
	keySecretTimeout   = 3 * time.Minute
	keyGoneTimeout     = 2 * time.Minute

	// j1AdminAlias is the alias of the admin key `jazo install` generated with
	// the master key in J1 (retries used default-admin-<unix>, never revoked here).
	j1AdminAlias = "default-admin"
	// The LiteLLM master key, read only to revoke the J1 admin key.
	litellmNamespace    = "jazo-gateway"
	litellmSecretName   = "litellm-secrets"
	litellmMasterKeyKey = "LITELLM_MASTER_KEY"

	operatorLogs = "consultez `kubectl -n jazo-product logs deploy/jazo-operator`"
)

var (
	apiKeyGVK = v1alpha1.GroupVersion.WithKind("ApiKey")
	tenantGVK = v1alpha1.GroupVersion.WithKind("Tenant")
)

// tenantNamespace is the namespace the operator creates for a Tenant.
func tenantNamespace(name string) string { return "tenant-" + name }

// errKeyNotIssued is returned when the operator did not write the Secret in time.
var errKeyNotIssued = errors.New("l'opérateur n'a pas produit la clé d'administration ; " + operatorLogs)

func (r *run) keyWait() KeyWait {
	w := r.Deps.KeyWait
	if w.Interval == 0 {
		w.Interval = keyPollInterval
	}
	if w.TenantTimeout == 0 {
		w.TenantTimeout = tenantReadyTimeout
	}
	if w.SecretTimeout == 0 {
		w.SecretTimeout = keySecretTimeout
	}
	if w.GoneTimeout == 0 {
		w.GoneTimeout = keyGoneTimeout
	}
	if w.ChatTimeout == 0 {
		w.ChatTimeout = chatReadyTimeout
	}
	return w
}

// defaultTenantAndAdminKey applies the default Tenant and the chat Tenant
// and waits for the default one to be Ready, then makes admin.key hold a key LiteLLM accepts: the existing file if
// valid, else the Secret written by the operator for the ApiKey
// default-admin, applied when absent and recreated when LiteLLM refuses its
// key. An admin.key no ApiKey manages (J1) is replaced by the managed key.
func (r *run) defaultTenantAndAdminKey(ctx context.Context) error {
	ca, err := r.trustedCA()
	if err != nil {
		return err
	}
	if err := r.applyDefaultTenant(ctx); err != nil {
		return err
	}
	if err := r.applyChatTenant(ctx); err != nil {
		return err
	}
	if err := r.waitTenantReady(ctx); err != nil {
		return err
	}
	managed, err := r.kube.GetObject(ctx, apiKeyGVK, tenantNamespace(defaultTenant), adminKeyName)
	if err != nil {
		return err
	}
	if managed == nil {
		if fileKey := r.fileAdminKey(); fileKey != "" {
			return r.replaceJ1AdminKey(ctx, fileKey, ca)
		}
	}

	key, fromFile, msg, err := r.currentAdminKey(ctx)
	if err != nil {
		return err
	}
	valid, err := r.checkKey(ctx, key, ca)
	if err != nil {
		return err
	}
	rejected := []string{key}
	if !valid && fromFile {
		// The operator may have reissued the key since admin.key was written.
		if sk := r.secretKey(ctx); sk != "" && sk != key {
			// The Secret of an ApiKey being deleted holds a key its finalizer is revoking.
			if !r.apiKeyDeleting(ctx) {
				if valid, err = r.checkKey(ctx, sk, ca); err != nil {
					return err
				}
			}
			if valid {
				key, fromFile = sk, false
				msg = "clé locale refusée par LiteLLM : relue depuis le Secret " + tenantNamespace(defaultTenant) + "/" + adminSecretName
			} else {
				rejected = append(rejected, sk)
			}
		}
	}
	if !valid {
		if key, err = r.recreateAdminKey(ctx, rejected); err != nil {
			return err
		}
		if valid, err = r.checkKey(ctx, key, ca); err != nil {
			return err
		}
		if !valid {
			return errors.New("la nouvelle clé d'administration est refusée par LiteLLM ; " + operatorLogs)
		}
		fromFile, msg = false, "clé refusée par LiteLLM : régénérée"
	}
	if !fromFile {
		if err := state.WriteSecretFile(r.st.AdminKeyPath, []byte(key)); err != nil {
			return err
		}
	}
	r.printf("  %s\n", msg)
	return nil
}

// waitTenantReady waits for the default Tenant to be Ready: the operator
// issues no key for a tenant whose namespace and LiteLLM team are not in
// place. Ready=False/KeycloakUnavailable is accepted with a warning: the
// operator applies the namespace, the LiteLLM team and the quota before the
// Keycloak group, so the key can be issued without Keycloak.
func (r *run) waitTenantReady(ctx context.Context) error {
	w := r.keyWait()
	var why, reason string
	err := poll(ctx, w.Interval, w.TenantTimeout, func() (bool, error) {
		obj, err := r.kube.GetObject(ctx, tenantGVK, "", defaultTenant)
		if err != nil {
			why, reason = err.Error(), ""
			return false, nil
		}
		var ready bool
		ready, reason, why = readyCondition(obj)
		return ready || reason == v1alpha1.ReasonKeycloakUnavailable, nil
	})
	if errors.Is(err, errPollTimeout) {
		return fmt.Errorf("le locataire %s n'est pas prêt après %s (%s) ; %s", defaultTenant, w.TenantTimeout, why, operatorLogs)
	}
	if err == nil && reason == v1alpha1.ReasonKeycloakUnavailable {
		r.printf("  ⚠ locataire %s sans groupe Keycloak (Keycloak indisponible) : la clé est émise, l'opérateur créera le groupe au retour de Keycloak\n", defaultTenant)
	}
	return err
}

// readyCondition reports whether obj has a Ready=True condition and, when
// not, the reason of the condition and why: its reason and message, or its
// absence.
func readyCondition(obj *unstructured.Unstructured) (ready bool, reason, why string) {
	if obj == nil {
		return false, "", "Tenant absent"
	}
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok || m["type"] != v1alpha1.ConditionReady {
			continue
		}
		if m["status"] == "True" {
			return true, "", ""
		}
		reason, _ := m["reason"].(string)
		return false, reason, fmt.Sprintf("%v : %v", m["reason"], m["message"])
	}
	return false, "", "condition Ready absente"
}

// fileAdminKey returns the key of admin.key, "" when absent or unreadable.
func (r *run) fileAdminKey() string {
	data, err := os.ReadFile(r.st.AdminKeyPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// replaceJ1AdminKey moves a cluster whose admin.key is not managed by an
// ApiKey (a J1 install, whose key was generated with the master key) to the
// managed key: the ApiKey default-admin is applied even if the local key is
// valid, admin.key is rewritten, then the J1 key is revoked (best effort).
func (r *run) replaceJ1AdminKey(ctx context.Context, fileKey string, ca []byte) error {
	key, err := r.issueAdminKey(ctx, []string{fileKey})
	if err != nil {
		return err
	}
	valid, err := r.checkKey(ctx, key, ca)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("la nouvelle clé d'administration est refusée par LiteLLM ; " + operatorLogs)
	}
	if err := state.WriteSecretFile(r.st.AdminKeyPath, []byte(key)); err != nil {
		return err
	}
	r.printf("  clé J1 remplacée par la clé gérée %s\n", adminKeyName)
	if err := r.revokeJ1Key(ctx, ca); err != nil {
		r.printf("  ⚠ révocation de l'ancienne clé J1 (alias %s) impossible : %v\n", j1AdminAlias, err)
	}
	return nil
}

// revokeJ1Key deletes the J1 admin key by its exact alias with the master key.
func (r *run) revokeJ1Key(ctx context.Context, ca []byte) error {
	master, err := r.kube.ReadSecretKey(ctx, litellmNamespace, litellmSecretName, litellmMasterKeyKey)
	if err != nil {
		return fmt.Errorf("lecture de la clé maître LiteLLM : %w", err)
	}
	c, err := r.Deps.LiteLLM(r.st.Endpoints["api"], strings.TrimSpace(string(master)), ca)
	if err != nil {
		return err
	}
	if err := c.DeleteKeyByAlias(ctx, j1AdminAlias); err != nil && !litellm.IsNotFound(err) {
		return err
	}
	return nil
}

// sharedModelsOfferedAnnotation lists, comma-separated and sorted, the shared
// models the installer has already added to a Tenant (default or chat). A
// shared model in this list is never added again: one an administrator
// removed by hand stays removed at the next install or upgrade.
const sharedModelsOfferedAnnotation = "jazo.ai/shared-models-offered"

// tenantWriteAttempts bounds the optimistic-lock retries of a Tenant write.
const tenantWriteAttempts = 5

// tenantPlan is what to write to a Tenant of the installer.
type tenantPlan struct {
	// models are the allowedModels to apply: those already there plus the
	// shared models not yet offered, sorted.
	models []string
	// offered is the new value of the annotation: the shared models offered
	// before and now, sorted.
	offered []string
	// resourceVersion is the one read; empty for a Tenant that does not exist.
	resourceVersion string
}

// planTenant reads the Tenant name and returns what to apply: its
// allowedModels plus the shared models of the revision that its annotation
// does not list yet. A Tenant without the annotation (created before it
// existed) is offered all of them once. Nothing is ever removed.
func (r *run) planTenant(ctx context.Context, name string) (tenantPlan, error) {
	obj, err := r.kube.GetObject(ctx, tenantGVK, "", name)
	if err != nil {
		return tenantPlan{}, err
	}
	p := tenantPlan{}
	var existing, offered []string
	if obj != nil {
		if existing, _, err = unstructured.NestedStringSlice(obj.Object, "spec", "allowedModels"); err != nil {
			return tenantPlan{}, fmt.Errorf("spec.allowedModels du Tenant %s illisible : %w", name, err)
		}
		offered = splitOffered(obj.GetAnnotations()[sharedModelsOfferedAnnotation])
		p.resourceVersion = obj.GetResourceVersion()
	}
	p.models = slices.Clone(existing)
	for _, m := range r.models {
		if !slices.Contains(offered, m) {
			p.models = append(p.models, m)
		}
	}
	slices.Sort(p.models)
	p.models = slices.Compact(p.models)
	p.offered = append(slices.Clone(offered), r.models...)
	slices.Sort(p.offered)
	p.offered = slices.Compact(p.offered)
	return p, nil
}

// splitOffered parses the annotation value.
func splitOffered(v string) []string {
	var out []string
	for _, m := range strings.Split(v, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// applyTenant plans and applies the Tenant name, with the manifest render
// builds. The apply carries the resourceVersion that was read: if someone
// else wrote the Tenant in between, the API server refuses it (conflict), and
// the Tenant is read and planned again, at most tenantWriteAttempts times, so
// that a concurrent change is never overwritten.
func (r *run) applyTenant(ctx context.Context, name string, render func(tenantPlan) ([]byte, error)) (tenantPlan, error) {
	for range tenantWriteAttempts {
		p, err := r.planTenant(ctx, name)
		if err != nil {
			return tenantPlan{}, err
		}
		manifest, err := render(p)
		if err != nil {
			return tenantPlan{}, err
		}
		_, err = r.kube.ApplyYAML(ctx, manifest)
		if err == nil {
			return p, nil
		}
		if !apierrors.IsConflict(err) {
			return tenantPlan{}, err
		}
	}
	return tenantPlan{}, fmt.Errorf("le Tenant %s a été modifié en parallèle à chacune des %d tentatives d'écriture : relancez la commande", name, tenantWriteAttempts)
}

// applyDefaultTenant applies the default Tenant: its allowedModels plus the
// shared models not yet offered to it (see applyTenant).
func (r *run) applyDefaultTenant(ctx context.Context) error {
	p, err := r.applyTenant(ctx, defaultTenant, func(p tenantPlan) ([]byte, error) { return tenantManifest(p) })
	if err != nil {
		return err
	}
	r.printf("  Tenant %s : modèles autorisés %s\n", defaultTenant, strings.Join(p.models, ", "))
	return nil
}

// applyChatTenant applies the Tenant chat (spec.chat.enabled): the operator
// issues its ApiKey chat, exports it to jazo-chat and writes the Open WebUI
// connection, which rolls Open WebUI. waitChat waits for the end of that
// rollout.
func (r *run) applyChatTenant(ctx context.Context) error {
	p, err := r.applyTenant(ctx, chatTenant, func(p tenantPlan) ([]byte, error) { return chatTenantManifest(p) })
	if err != nil {
		return err
	}
	r.printf("  Tenant %s : interface de chat, modèles autorisés %s\n", chatTenant, strings.Join(p.models, ", "))
	return nil
}

// apiKeyDeleting reports whether the admin ApiKey has a deletionTimestamp;
// a read error counts as no.
func (r *run) apiKeyDeleting(ctx context.Context) bool {
	obj, err := r.kube.GetObject(ctx, apiKeyGVK, tenantNamespace(defaultTenant), adminKeyName)
	return err == nil && obj != nil && obj.GetDeletionTimestamp() != nil
}

// currentAdminKey returns the admin key to check, whether it comes from
// admin.key, and the message to print if LiteLLM accepts it.
func (r *run) currentAdminKey(ctx context.Context) (key string, fromFile bool, msg string, err error) {
	data, err := os.ReadFile(r.st.AdminKeyPath)
	switch {
	case err == nil && strings.TrimSpace(string(data)) != "":
		return strings.TrimSpace(string(data)), true, "clé d'administration existante conservée", nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", false, "", err
	}
	ns := tenantNamespace(defaultTenant)
	if sk := r.secretKey(ctx); sk != "" {
		return sk, false, "clé d'administration relue depuis le Secret " + ns + "/" + adminSecretName, nil
	}
	key, err = r.issueAdminKey(ctx, nil)
	return key, false, "clé d'administration émise par l'opérateur (ApiKey " + ns + "/" + adminKeyName + ")", err
}

// secretKey returns the key held by the Secret of the admin ApiKey, or ""
// when it cannot be read.
func (r *run) secretKey(ctx context.Context) string {
	v, err := r.kube.ReadSecretKey(ctx, tenantNamespace(defaultTenant), adminSecretName, apiKeySecretKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(v))
}

// checkKey waits for LiteLLM, then reports whether it accepts key; only a
// 401/403 means no.
func (r *run) checkKey(ctx context.Context, key string, ca []byte) (bool, error) {
	c, err := r.Deps.LiteLLM(r.st.Endpoints["api"], key, ca)
	if err != nil {
		return false, err
	}
	if err := waitHealthy(ctx, c); err != nil {
		return false, err
	}
	if _, err := c.Models(ctx); err != nil {
		if litellm.IsUnauthorized(err) {
			return false, nil
		}
		return false, fmt.Errorf("vérification de la clé d'administration : %w", err)
	}
	return true, nil
}

// recreateAdminKey deletes the ApiKey, waits until its finalizer has revoked
// the LiteLLM key and the object is gone, then applies it again and returns
// the new key, which must differ from the rejected ones.
func (r *run) recreateAdminKey(ctx context.Context, rejected []string) (string, error) {
	ns := tenantNamespace(defaultTenant)
	r.printf("  clé refusée par LiteLLM : recréation de l'ApiKey %s/%s\n", ns, adminKeyName)
	if err := r.kube.DeleteObject(ctx, apiKeyGVK, ns, adminKeyName); err != nil {
		return "", err
	}
	w := r.keyWait()
	var lastErr error
	err := poll(ctx, w.Interval, w.GoneTimeout, func() (bool, error) {
		exists, err := r.kube.ObjectExists(ctx, apiKeyGVK, ns, adminKeyName)
		lastErr = err
		return err == nil && !exists, nil
	})
	switch {
	case errors.Is(err, errPollTimeout) && lastErr != nil:
		return "", fmt.Errorf("l'ApiKey %s/%s existe peut-être encore après %s (dernière erreur : %v) ; %s", ns, adminKeyName, w.GoneTimeout, lastErr, operatorLogs)
	case errors.Is(err, errPollTimeout):
		return "", fmt.Errorf("l'ApiKey %s/%s existe encore après %s (finalizer jazo.ai/apikey) ; %s", ns, adminKeyName, w.GoneTimeout, operatorLogs)
	}
	if err != nil {
		return "", err
	}
	return r.issueAdminKey(ctx, rejected)
}

// issueAdminKey applies the ApiKey (retried: the operator creates the
// tenant namespace asynchronously) and waits for its Secret to hold a key
// not in rejected (a Secret left by a deleted ApiKey is garbage collected
// asynchronously).
func (r *run) issueAdminKey(ctx context.Context, rejected []string) (string, error) {
	ak, err := apiKeyManifest()
	if err != nil {
		return "", err
	}
	ns := tenantNamespace(defaultTenant)
	w := r.keyWait()
	var key string
	var applyErr error
	applied := false
	err = poll(ctx, w.Interval, w.SecretTimeout, func() (bool, error) {
		if !applied {
			if _, applyErr = r.kube.ApplyYAML(ctx, ak); applyErr != nil {
				return false, nil
			}
			applied = true
		}
		v, err := r.kube.ReadSecretKey(ctx, ns, adminSecretName, apiKeySecretKey)
		if err != nil {
			return false, nil
		}
		key = strings.TrimSpace(string(v))
		return key != "" && !slices.Contains(rejected, key), nil
	})
	switch {
	case errors.Is(err, errPollTimeout) && !applied:
		return "", fmt.Errorf("application de l'ApiKey %s/%s impossible : %w", ns, adminKeyName, applyErr)
	case errors.Is(err, errPollTimeout):
		return "", errKeyNotIssued
	case err != nil:
		return "", err
	}
	return key, nil
}

var errPollTimeout = errors.New("poll timeout")

// poll calls done every interval until it reports true, returning
// errPollTimeout after timeout and the context error if ctx ends first.
func poll(ctx context.Context, interval, timeout time.Duration, done func() (bool, error)) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errPollTimeout
		case <-time.After(interval):
		}
	}
}
