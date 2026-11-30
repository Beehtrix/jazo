// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product

import (
	"fmt"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ReservedTenantName is the name of the Keycloak group of the platform
// administrators; no tenant may use it.
const ReservedTenantName = "platform-admins"

// MaxTenantNameLength is the longest tenant name: the namespace tenant-<name>
// must be a DNS label of at most 63 characters (the CRD enforces the same).
const MaxTenantNameLength = 56

// ValidTenantName checks that name can be a tenant name: a DNS label of 1 to
// MaxTenantNameLength characters other than ReservedTenantName. The message
// is meant for the user.
func ValidTenantName(name string) error {
	if name == ReservedTenantName {
		return fmt.Errorf("le nom de locataire « %s » est réservé aux administrateurs de la plateforme", name)
	}
	if len(name) > MaxTenantNameLength {
		return fmt.Errorf("nom de locataire invalide « %s » : %d caractères au plus (l'espace de noms tenant-<nom> est limité à 63)", name, MaxTenantNameLength)
	}
	if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
		return fmt.Errorf("nom de locataire invalide « %s » : %s", name, errs[0])
	}
	return nil
}

// ValidDeploymentName checks that name can be the name of a ModelDeployment:
// a DNS label. The message is meant for the user.
func ValidDeploymentName(name string) error {
	if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
		return fmt.Errorf("nom de modèle invalide « %s » : %s", name, errs[0])
	}
	return nil
}

// maxServedNameLength bounds an allowed model name: "<tenant>/<model>".
const maxServedNameLength = 127

// servedNamePattern is a model name as LiteLLM serves it: a catalogue-style
// identifier (the pattern of spec.model), optionally prefixed by "<tenant>/".
var servedNamePattern = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?/)?[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidServedModelName checks an entry of a tenant's allowedModels: a served
// model name or an alias. The message is meant for the user.
func ValidServedModelName(name string) error {
	if len(name) > maxServedNameLength || !servedNamePattern.MatchString(name) {
		return fmt.Errorf("nom de modèle autorisé invalide « %s »", name)
	}
	return nil
}

// keySecretSuffix ends the name of the Secret of every ApiKey.
const keySecretSuffix = "-apikey"

// ValidKeyName checks that name can be the name of an ApiKey made through
// the API: a DNS label whose Secret <name>-apikey is a DNS label too, and
// that does not itself end in -apikey (that suffix is reserved to the
// Secrets of keys). The message is meant for the user.
func ValidKeyName(name string) error {
	if strings.HasSuffix(name, keySecretSuffix) {
		return fmt.Errorf("nom de clé invalide « %s » : le suffixe -apikey est réservé", name)
	}
	if errs := validation.IsDNS1123Label(KeySecretName(name)); len(errs) > 0 {
		return fmt.Errorf("nom de clé invalide « %s » : %s", name, errs[0])
	}
	if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
		return fmt.Errorf("nom de clé invalide « %s » : %s", name, errs[0])
	}
	return nil
}

// ValidExistingKeyName checks the name of an ApiKey that may already exist
// (made by the CLI too): a DNS label whose Secret name is a DNS label. Unlike
// ValidKeyName it accepts the -apikey suffix.
func ValidExistingKeyName(name string) error {
	if errs := validation.IsDNS1123Label(name); len(errs) > 0 {
		return fmt.Errorf("nom de clé invalide « %s » : %s", name, errs[0])
	}
	if errs := validation.IsDNS1123Label(KeySecretName(name)); len(errs) > 0 {
		return fmt.Errorf("nom de clé invalide « %s » : %s", name, errs[0])
	}
	return nil
}
