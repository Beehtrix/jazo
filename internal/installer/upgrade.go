// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

// jazo upgrade: steps 5 to 8 of Run on an installed cluster, step 9 on a
// cluster installed before the product layer, then a check of the admin key
// (ADR 0002, « Mise à niveau »).

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/state"
)

const rootKustomization = "jazo-root"

var kustomizationGVK = schema.GroupVersionKind{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "Kustomization"}

// errAdminKeyRejected is returned when LiteLLM refuses admin.key after an upgrade.
var errAdminKeyRejected = errors.New("la clé d'administration (admin.key) est refusée par LiteLLM : relancez `jazo install` pour la régénérer")

// ConfigFromState returns the configuration of an installed cluster: the
// one recorded at install time, else (older states) the defaults of its
// profile with its name, domain and HTTPS port. The platformCore settings
// are cleared: an upgrade delivers the platform-core of the binary.
func ConfigFromState(st *state.Cluster) *config.Config {
	var cfg config.Config
	if st.Config != nil {
		cfg = *st.Config
	} else {
		profile := config.Profile(st.Profile)
		if profile == "" {
			profile = config.ProfileLocal
		}
		cfg = *config.Default(profile)
		if st.Domain != "" {
			cfg.Domain = st.Domain
		}
		if u, err := url.Parse(st.Endpoints["api"]); err == nil {
			if p, err := strconv.Atoi(u.Port()); err == nil {
				cfg.Ports.HTTPS = p
			}
		}
	}
	cfg.Name = st.Name
	cfg.PlatformCore = config.PlatformCore{}
	return &cfg
}

// Upgrade moves the installed cluster Cfg.Name to the platform-core and
// operator of this binary: publication of both artifacts under the binary's
// tag, cluster variables (existing Secrets are kept), Flux bootstrap on the
// new tag and reconciliation until every Kustomization applied it. When
// jazo-root already applied the pushed digest, the variables and the
// bootstrap are skipped but the reconciliation is still awaited (the child
// Kustomizations may lag behind jazo-root, e.g. after a timed-out upgrade).
// On a cluster installed before the product layer (no Tenant in the state or
// in the cluster), step 9 of `jazo install` then creates the default Tenant
// and the managed admin key. The admin key is checked last; otherwise no
// Tenant or ApiKey is changed. On a cluster that already has the default
// Tenant, its allowedModels gain the shared models of the new revision (a
// union: nothing is removed) and the Tenant chat is applied, so a J2b or J2c
// cluster gets the chat models and embed-default.
// A revision the state does not record yet is appended to its history.
func (i *Installer) Upgrade(ctx context.Context) error {
	name := i.Cfg.Name
	st, err := state.Load(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("aucun cluster %s : lancez `jazo install`", name)
	}
	if err != nil {
		return err
	}
	// Work on copies: the configuration may be completed from the cluster.
	inst, cfg := *i, *i.Cfg
	inst.Cfg = &cfg
	r := &run{Installer: &inst, start: i.Deps.Now(), dir: state.Dir(name), st: st}
	// The configured platformCore.version does not apply: an upgrade delivers this binary.
	r.tag = tag("", i.Version, r.start)
	r.version = version("", i.Version)
	if r.kube, err = i.Deps.NewKube(st.Kubeconfig); err != nil {
		return fmt.Errorf("connexion au cluster : %w", err)
	}
	if st.Config == nil {
		if err := r.configFromCluster(ctx); err != nil {
			return err
		}
	}
	from, err := r.rootRevision(ctx)
	if err != nil {
		return err
	}

	var rec *state.UpgradeRecord
	needTenant := false
	upToDate := func() bool { return r.upToDate }
	err = r.runSteps(ctx, []step{
		// Before the publication: the Secrets of the new revision (e.g.
		// litellm-audit, read by the LiteLLM pod) must exist before Flux can
		// apply it, even when the tag it follows is re-pushed with new
		// content. Existing Secrets are kept; this runs even when the
		// platform turns out to be up to date (nothing is then created).
		{label: "Secrets du cluster", fn: r.ensureSecrets},
		{label: "Publication des artefacts " + r.tag, fn: func(ctx context.Context) error {
			if err := r.publish(ctx); err != nil {
				return err
			}
			if from != "" && digestOf(from) == r.digest {
				// Flux follows the tag it was bootstrapped on: wait on that one.
				r.upToDate, r.tag = true, strings.TrimSuffix(from, "@"+r.digest)
				r.printf("  plateforme déjà à jour (%s) : vérification de la réconciliation…\n", shortDigest(r.digest))
			}
			return nil
		}},
		// In cloud the credential Secrets are refreshed even when the
		// platform is up to date: a rotated registry or DNS key must reach
		// the cluster without a new revision (Review Focus 4).
		// After the publication: the variables name the operator image just
		// pushed under r.tag.
		{label: "Variables du cluster", fn: func(ctx context.Context) error {
			if r.upToDate {
				r.printf("  variables inchangées (plateforme à jour) : mise à jour des identifiants seulement\n")
				return r.credentialSecrets(ctx)
			}
			return r.credentialsAndVars(ctx)
		}, skip: func() bool { return r.upToDate && !r.cloud() }},
		{label: "Amorçage de Flux", fn: r.bootstrap, skip: upToDate},
		{label: "Réconciliation de la plateforme", fn: func(ctx context.Context) error {
			if err := r.reconcile(ctx); err != nil {
				return err
			}
			// The cluster is on the new revision: record it even if the key check fails.
			if rec, err = r.recordUpgrade(from); err != nil {
				return err
			}
			needTenant, err = r.needsDefaultTenant(ctx)
			return err
		}},
		// Always run (idempotent server-side apply): a cluster installed
		// before J2d has the default Tenant but no Tenant chat.
		{label: "Locataires default et chat", fn: r.refreshTenants, skip: func() bool { return needTenant },
			skipWhy: "créés à l'étape suivante"},
		{label: "Locataire par défaut et clé d'administration", fn: r.migrateDefaultTenant, skip: func() bool { return !needTenant }},
		{label: "Vérification de la clé d'administration", fn: r.checkAdminKey},
	})
	if err != nil {
		return err
	}

	to := r.revision()
	if rec != nil {
		r.printf("\nRévision : %s → %s\n", orUnknown(rec.From), to)
	} else {
		r.printf("\nRévision : %s (inchangée)\n", to)
	}
	r.printf("Mise à niveau terminée en %s\n", minSec(r.elapsed()))
	r.printf("État : plateforme prête sur la révision %s, clé d'administration valide\n", to)
	return nil
}

// needsDefaultTenant reports whether the cluster predates the product layer
// (a J1 install): the state records no tenant, or the cluster has no Tenant
// default. It is asked once the new revision (and its CRDs) is applied.
func (r *run) needsDefaultTenant(ctx context.Context) (bool, error) {
	if r.st.Tenant == "" {
		return true, nil
	}
	obj, err := r.kube.GetObject(ctx, tenantGVK, "", defaultTenant)
	if err != nil {
		return false, fmt.Errorf("lecture du Tenant %s : %w", defaultTenant, err)
	}
	return obj == nil, nil
}

// refreshTenants applies the default Tenant with its allowedModels plus the
// shared models of the revision not yet offered to it, then the Tenant chat,
// with the field manager of `jazo install`. The Tenants are not waited for
// (the admin key check that follows does not depend on them); the chat
// interface is, as at the end of `jazo install`. On a platform whose chat
// already serves, that wait is one read: it does not see a rollout the
// operator has yet to start for a Tenant chat this revision changed.
func (r *run) refreshTenants(ctx context.Context) error {
	if err := r.applyDefaultTenant(ctx); err != nil {
		return err
	}
	if err := r.applyChatTenant(ctx); err != nil {
		return err
	}
	return r.waitChat(ctx)
}

// migrateDefaultTenant runs step 9 of `jazo install` (default Tenant,
// managed admin key, wait for the chat) on a cluster installed before them,
// and records the tenant in the state.
func (r *run) migrateDefaultTenant(ctx context.Context) error {
	if err := r.tenantsKeyAndChat(ctx); err != nil {
		return err
	}
	r.st.Tenant = defaultTenant
	return state.Save(r.st)
}

// configFromCluster completes the configuration of a state written before
// it was recorded with the cluster variables (allowInternet, domain, HTTPS
// port), rather than resetting them to the profile defaults.
func (r *run) configFromCluster(ctx context.Context) error {
	fail := func(err error) error {
		return fmt.Errorf("état local antérieur à la mise à niveau et configuration du cluster illisible (ConfigMap %s/%s) : %w ; relancez `jazo install --config <fichier>`",
			fluxNamespace, clusterVarsCM, err)
	}
	vars, err := r.kube.ReadConfigMap(ctx, fluxNamespace, clusterVarsCM)
	if err != nil {
		return fail(err)
	}
	allow, err := strconv.ParseBool(vars["JAZO_ALLOW_INTERNET"])
	if err != nil {
		return fail(fmt.Errorf("JAZO_ALLOW_INTERNET %q", vars["JAZO_ALLOW_INTERNET"]))
	}
	port, err := strconv.Atoi(vars["JAZO_HTTPS_PORT"])
	if err != nil {
		return fail(fmt.Errorf("JAZO_HTTPS_PORT %q", vars["JAZO_HTTPS_PORT"]))
	}
	if vars["JAZO_DOMAIN"] == "" {
		return fail(errors.New("JAZO_DOMAIN absent"))
	}
	r.Cfg.AllowInternet, r.Cfg.Ports.HTTPS, r.Cfg.Domain = allow, port, vars["JAZO_DOMAIN"]
	cfg := *r.Cfg
	r.st.Config = &cfg
	r.printf("⚠ état local antérieur à la mise à niveau : configuration relue depuis le cluster (allowInternet %t, domaine %s, port HTTPS %d ; registre et port HTTP par défaut)\n",
		allow, cfg.Domain, port)
	return nil
}

// rootRevision returns the revision applied by the root Kustomization, or ""
// when it is absent or has not applied any yet.
func (r *run) rootRevision(ctx context.Context) (string, error) {
	obj, err := r.kube.GetObject(ctx, kustomizationGVK, fluxNamespace, rootKustomization)
	if err != nil {
		return "", fmt.Errorf("lecture de la révision appliquée (Kustomization %s/%s) : %w", fluxNamespace, rootKustomization, err)
	}
	if obj == nil {
		return "", nil
	}
	rev, _, _ := unstructured.NestedString(obj.Object, "status", "lastAppliedRevision")
	return rev, nil
}

// recordUpgrade saves the new version and appends the upgrade to the
// history, unless the state already records the revision; it returns the
// appended record. When Flux had already applied the revision (re-run after
// a timed-out wait), From is the revision the state recorded last.
func (r *run) recordUpgrade(from string) (*state.UpgradeRecord, error) {
	to := r.revision()
	n := len(r.st.Upgrades)
	if (n > 0 && r.st.Upgrades[n-1].To == to) || (r.upToDate && r.st.PlatformCoreVersion == r.tag) {
		return nil, nil
	}
	if from == to {
		from = r.st.PlatformCoreVersion
		if n > 0 {
			from = r.st.Upgrades[n-1].To
		}
	}
	r.st.PlatformCoreVersion = r.tag
	if _, ok := r.st.Endpoints["chat"]; !ok && r.st.Config != nil {
		// Clusters installed before J2d: the chat interface arrives with the upgrade.
		if r.st.Endpoints == nil {
			r.st.Endpoints = map[string]string{}
		}
		r.st.Endpoints["chat"] = r.st.Config.BaseURL("chat")
	}
	r.st.Upgrades = append(r.st.Upgrades, state.UpgradeRecord{From: from, To: to, At: r.start, Duration: r.elapsed()})
	if err := state.Save(r.st); err != nil {
		return nil, err
	}
	return &r.st.Upgrades[len(r.st.Upgrades)-1], nil
}

// checkAdminKey checks that LiteLLM still accepts admin.key.
func (r *run) checkAdminKey(ctx context.Context) error {
	data, err := os.ReadFile(r.st.AdminKeyPath)
	if err != nil {
		return fmt.Errorf("lecture de la clé d'administration : %w ; relancez `jazo install`", err)
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return fmt.Errorf("la clé d'administration %s est vide : relancez `jazo install`", r.st.AdminKeyPath)
	}
	ca, err := r.trustedCA()
	if err != nil {
		return fmt.Errorf("lecture du certificat CA du cluster : %w ; relancez `jazo install`", err)
	}
	valid, err := r.checkKey(ctx, key, ca)
	if err != nil {
		return err
	}
	if !valid {
		return errAdminKeyRejected
	}
	r.printf("  clé d'administration acceptée par LiteLLM\n")
	return nil
}

// shortDigest abbreviates sha256:<64 hex> to sha256:<12 hex>.
func shortDigest(d string) string {
	const n = len("sha256:") + 12
	if len(d) > n {
		return d[:n]
	}
	return d
}

func orUnknown(s string) string {
	if s == "" {
		return "(inconnue)"
	}
	return s
}
