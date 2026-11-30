// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package apikey

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"jazo.ai/platform/api/v1alpha1"
)

// Alias returns the LiteLLM alias of the key of ApiKey namespace/name.
func Alias(namespace, name string) string { return namespace + "/" + name }

// SecretName returns the Secret holding the key of ApiKey name.
func SecretName(name string) string { return name + "-apikey" }

// effectiveModels returns the models of the key: spec.models when set,
// otherwise the models allowed to the tenant. It also returns the requested
// models the tenant does not allow. LiteLLM reads an empty list as
// "every model", so the caller must refuse an empty result.
func effectiveModels(ak *v1alpha1.ApiKey, tn *v1alpha1.Tenant) (models, refused []string) {
	if len(ak.Spec.Models) == 0 {
		return slices.Clone(tn.Spec.AllowedModels), nil
	}
	for _, m := range ak.Spec.Models {
		if !slices.Contains(tn.Spec.AllowedModels, m) {
			refused = append(refused, m)
		}
	}
	return slices.Clone(ak.Spec.Models), refused
}

// sameSet reports whether a and b hold the same models, in any order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// modelsMessage explains why no key is issued for the models of ak.
func modelsMessage(tenant string, models, refused []string) string {
	if len(refused) > 0 {
		return fmt.Sprintf("models not allowed by tenant %s: %s", tenant, strings.Join(refused, ", "))
	}
	if len(models) == 0 {
		return fmt.Sprintf("tenant %s allows no model; a key without models would reach every model", tenant)
	}
	return ""
}

// keyDuration returns the LiteLLM duration of a key expiring at expiresAt:
// the minutes left, rounded up ("<N>m"), empty without expiry. expired is
// true when expiresAt is not after now.
func keyDuration(expiresAt *time.Time, now time.Time) (duration string, expired bool) {
	if expiresAt == nil {
		return "", false
	}
	left := expiresAt.Sub(now)
	if left <= 0 {
		return "", true
	}
	minutes := (left + time.Minute - 1) / time.Minute
	return fmt.Sprintf("%dm", minutes), false
}
