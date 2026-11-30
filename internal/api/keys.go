// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
)

// DefaultKeyWait is how long the creation of a key waits for its Secret. The
// server's WriteTimeout (60 s) and the Kubernetes client's timeout (20 s per
// call) both leave room for it.
const DefaultKeyWait = 30 * time.Second

// keyResponse is an API key as the list shows it: nothing of its Secret, its
// LiteLLM identifiers or its models.
type keyResponse struct {
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	CreatedAt string `json:"createdAt"`
}

// keyPhase summarizes the Ready condition: Deleting (being revoked), Ready, NotReady (the operator
// refused or could not issue the key), Pending (not looked at yet).
func keyPhase(k *v1alpha1.ApiKey) string {
	c := meta.FindStatusCondition(k.Status.Conditions, v1alpha1.ConditionReady)
	switch {
	case k.DeletionTimestamp != nil:
		return "Deleting"
	case c == nil:
		return "Pending"
	case c.Status == metav1.ConditionTrue:
		return "Ready"
	}
	return "NotReady"
}

func listKeys(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t, ok := existingTenant(o, w, r)
		if !ok {
			return
		}
		keys, err := o.Product.ListKeys(r.Context(), t.Name)
		if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		out := []keyResponse{}
		for i := range keys {
			out = append(out, keyResponse{Name: keys[i].Name, Phase: keyPhase(&keys[i]),
				CreatedAt: keys[i].CreationTimestamp.UTC().Format(time.RFC3339)})
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": out}) // sorted by name by the backend
	}
}

type keyCreateBody struct {
	Name string `json:"name"`
}

// keyCreateResponse is the only place a key value is ever written to a
// response: the answer to the creation of that very key.
type keyCreateResponse struct {
	Name       string     `json:"name"`
	Value      string     `json:"value"`
	Equivalent Equivalent `json:"equivalent"`
}

// createKey issues a key for the tenant of the path, like `jazo key create`.
// It creates the ApiKey (never overwrites: 409 when the name is taken), waits
// for the operator's Secret and returns the value it holds, but only once that
// Secret is controlled by the ApiKey just created, so that the Secret of an
// earlier key of the same name is never handed out. The value is not logged,
// not kept and not repeated: the key is the only copy a caller gets.
func createKey(o Options) http.HandlerFunc {
	wait := o.KeyWait
	if wait <= 0 {
		wait = DefaultKeyWait
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := pathTenant(w, r); !ok {
			return
		}
		var b keyCreateBody
		if !decodeBody(w, r, &b) {
			return
		}
		if product.ValidKeyName(b.Name) != nil {
			invalid(w, "Le nom de la clé doit être une étiquette DNS (lettres minuscules, chiffres et tirets, 56 caractères au plus) ne se terminant pas par « -apikey ».")
			return
		}
		t, ok := existingTenant(o, w, r)
		if !ok || !ensureReady(w, t) {
			return
		}
		ctx := r.Context()
		ns := product.TenantNamespace(t.Name)
		k := &v1alpha1.ApiKey{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: b.Name}, Spec: v1alpha1.ApiKeySpec{Name: b.Name}}
		if err := o.Product.CreateKey(ctx, k); err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		// The key exists from here on, whatever happens to the wait below.
		logWrite(o, r, actionKeyCreate, t.Name, b.Name)
		// The whole wait is bounded, the last read included.
		wctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		value, err := o.Product.WaitOwnedKeySecret(wctx, ns, product.KeySecretName(b.Name), k.UID, wait)
		if err != nil {
			// The key exists now: whatever went wrong, a retry can only answer
			// 409, so every failure says to delete it and create it again. The
			// cause (never a value) goes to the log.
			o.Log.Warn("key created but its Secret was not issued", "tenant", t.Name, "key", b.Name,
				"cause", truncate(err.Error(), maxCauseBytes))
			WriteError(w, http.StatusGatewayTimeout, CodeKeyNotIssued,
				"La clé a été créée, mais sa valeur n'a pas pu être remise dans le délai imparti ; supprimez-la puis créez-la de nouveau.")
			return
		}
		writeJSON(w, http.StatusCreated, keyCreateResponse{
			Name: b.Name, Value: strings.TrimSpace(string(value)), Equivalent: equivKeyCreate(b.Name, t.Name)})
	}
}

// deleteKey revokes a key, like `jazo key revoke`; the operator's finalizer
// revokes it in LiteLLM. It does not wait. A key the platform manages (applied
// by its Flux, or controlled by another object: the key of the chat
// interface) is refused: it would come back, or break what depends on it.
func deleteKey(o Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("key")
		// Any key the list shows can be revoked: the -apikey suffix rule is for
		// creation only (the CLI accepts such a name).
		if product.ValidExistingKeyName(name) != nil {
			writeNotFound(w)
			return
		}
		t, ok := existingTenant(o, w, r)
		if !ok {
			return
		}
		// The installer's admin key: `jazo upgrade` stops until `jazo install`
		// is run again if it is gone. Refused for every role.
		if t.Name == product.DefaultTenant && name == product.AdminKeyName {
			WriteError(w, http.StatusConflict, CodeConflict, "Cette clé est celle de l'installeur : elle ne peut pas être supprimée par l'API.")
			return
		}
		k, err := o.Product.GetKey(r.Context(), t.Name, name)
		if err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		if _, flux := k.Labels[product.FluxKustomizationLabel]; flux || metav1.GetControllerOf(k) != nil {
			WriteError(w, http.StatusConflict, CodeConflict, "Cette clé est gérée par la plateforme : elle ne peut pas être supprimée par l'API.")
			return
		}
		if err := o.Product.DeleteKey(r.Context(), t.Name, name); err != nil {
			backendError(w, o.Log, r, err)
			return
		}
		logWrite(o, r, actionKeyDelete, t.Name, name)
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "equivalent": equivKeyRevoke(name, t.Name)})
	}
}
