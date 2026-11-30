// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package installer orchestrates `jazo install`: k3d registry and cluster
// (local profile; the cloud profile receives a kubeconfig and a registry),
// Flux, the platform-core artifact and operator image, secrets, reconciliation, then the
// default Tenant and its admin ApiKey (issued by the JAZO operator).
package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"jazo.ai/platform/internal/artifact"
	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/k3d"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/preflight"
	"jazo.ai/platform/internal/secrets"
	"jazo.ai/platform/internal/state"
)

const (
	defaultTimeout = 20 * time.Minute
	healthTimeout  = 2 * time.Minute
	healthInterval = 5 * time.Second

	fluxNamespace  = "flux-system"
	clusterVarsCM  = "jazo-cluster-vars"
	artifactRepo   = "jazo/platform-core"
	operatorRepo   = "jazo/operator"
	apiRepo        = "jazo/api"
	artifactSource = "jazo.ai/platform"
	// operatorDigestAnnotation records the operator image digest in the
	// platform-core artifact, so that the artifact digest changes with the operator.
	operatorDigestAnnotation = "ai.jazo.operator.digest"
	// apiDigestAnnotation does the same for the jazo-api image.
	apiDigestAnnotation = "ai.jazo.api.digest"
	// consoleNamespace holds jazo-api (Flux Kustomization product-api).
	consoleNamespace = "jazo-console"

	modelsNamespace     = "jazo-models"
	modelsKustomization = "models"
	// operatorKustomization deploys the JAZO operator, which renders the
	// model pods.
	operatorKustomization = "product-operator"
	// gatewayNamespace holds the gateway and its Certificates.
	gatewayNamespace = "jazo-gateway"
	// modelsGrace is how long the models Kustomization may stay not Ready
	// before the installer looks for a failed init container.
	modelsGrace = 90 * time.Second

	// registrySecret is the dockerconfigjson pull secret of the private cloud
	// registry, in flux-system (OCIRepository), jazo-product (operator) and
	// jazo-console (API).
	registrySecret = "jazo-registry"
	// dnsSecretNamespace/dnsSecretName hold the Scaleway API key of the
	// DNS-01 webhook (tls.mode dns01).
	dnsSecretNamespace = "cert-manager"
	dnsSecretName      = "scaleway-dns"
	// envoyServiceSelector finds the Envoy Service of the Gateway jazo
	// (created by Envoy Gateway, in its own namespace).
	envoyServiceSelector = "gateway.envoyproxy.io/owning-gateway-name=jazo,gateway.envoyproxy.io/owning-gateway-namespace=" + gatewayNamespace
	lbPollInterval       = 5 * time.Second
	lbTimeout            = 5 * time.Minute
)

type k3dAPI interface {
	RegistryExists(ctx context.Context, name string) (bool, error)
	CreateRegistry(ctx context.Context, name string, port int) error
	ClusterExists(ctx context.Context, name string) (bool, error)
	CreateCluster(ctx context.Context, name string, o k3d.ClusterOptions) error
	WriteKubeconfig(ctx context.Context, name, path string) error
}

// kubeAPI is the cluster-side work, bound to one kubeconfig.
type kubeAPI interface {
	EnsureSecrets(ctx context.Context) (*secrets.ClusterSecrets, error)
	EnsureConfigMap(ctx context.Context, ns, name string, data map[string]string) error
	ReadConfigMap(ctx context.Context, ns, name string) (map[string]string, error)
	ReadSecretKey(ctx context.Context, ns, name, key string) ([]byte, error)
	FailedInitContainer(ctx context.Context, ns string) (*kube.InitFailure, error)
	NodeArchitecture(ctx context.Context) (string, error)
	ApplyYAML(ctx context.Context, manifest []byte) ([]kube.Applied, error)
	DeleteObject(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) error
	ObjectExists(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) (bool, error)
	// GetObject returns nil and no error for an absent object.
	GetObject(ctx context.Context, gvk schema.GroupVersionKind, ns, name string) (*unstructured.Unstructured, error)
	// ApplyCredentialSecret creates or updates (overwrites) a Secret holding
	// externally-sourced credentials; see kube.Client.ApplyCredentialSecret.
	ApplyCredentialSecret(ctx context.Context, ns, name string, typ corev1.SecretType, data map[string][]byte) (kube.SecretChange, error)
	// ServiceLoadBalancerIP returns the load balancer IP of the Service
	// matching selector ("" while pending; found false without a Service).
	ServiceLoadBalancerIP(ctx context.Context, selector string) (found bool, ip string, err error)
}

type fluxAPI interface {
	Install(ctx context.Context, k kubeAPI, out io.Writer) error
	Bootstrap(ctx context.Context, k kubeAPI, s flux.Source) error
	WaitReady(ctx context.Context, k kubeAPI, o flux.WaitOptions) error
}

// litellmAPI validates the admin key: the key itself is issued by the operator.
type litellmAPI interface {
	Health(ctx context.Context) error
	Models(ctx context.Context) ([]string, error)
	// DeleteKeyByAlias needs the master key; a missing key is not an error.
	DeleteKeyByAlias(ctx context.Context, alias string) error
}

// KeyWait bounds the waits on the operator for the default tenant, the
// admin key and the chat interface; zero fields take the defaults (poll
// every 2 s, Tenant Ready within 90 s, Secret within 3 min, ApiKey gone
// within 2 min, Open WebUI back with the key of the Tenant chat within
// 6 min).
type KeyWait struct {
	Interval      time.Duration
	TenantTimeout time.Duration
	SecretTimeout time.Duration
	GoneTimeout   time.Duration
	ChatTimeout   time.Duration
}

// LBWait bounds the wait for the cloud load balancer to get the reserved
// IP; zero fields take the defaults (poll every 5 s, within 5 min).
type LBWait struct {
	Interval time.Duration
	Timeout  time.Duration
}

// Deps are the side-effecting collaborators of the installer; RealDeps wires
// the production ones.
type Deps struct {
	Preflight func(ctx context.Context) ([]preflight.Result, bool)
	K3d       k3dAPI
	NewKube   func(kubeconfig string) (kubeAPI, error)
	// Push and PushImage authenticate with auth when not nil (cloud registry).
	Push func(ctx context.Context, dir, ref string, m artifact.Meta, auth authn.Authenticator) (string, error)
	// PushImage pushes a container image and returns "<repo>@sha256:<digest>".
	PushImage func(ctx context.Context, ref string, img v1.Image, auth authn.Authenticator) (string, error)
	// OperatorBinary returns the embedded jazo-operator binary for linux/<arch>.
	OperatorBinary func(arch string) ([]byte, error)
	// APIBinary returns the embedded jazo-api binary for linux/<arch>.
	APIBinary func(arch string) ([]byte, error)
	Flux      fluxAPI
	LiteLLM   func(baseURL, key string, caPEM []byte) (litellmAPI, error)
	KeyWait   KeyWait
	LBWait    LBWait
	Now       func() time.Time
	Out       io.Writer
}

// Installer installs the platform described by Cfg.
type Installer struct {
	Cfg     *config.Config
	Version string // binary version, used for the artifact tag
	// Source holds the platform-core tree under SourceRoot ("." when Source is the tree itself).
	Source     fs.FS
	SourceRoot string
	Timeout    time.Duration // reconciliation timeout; zero means 20 minutes
	Deps       Deps
}

// run carries the values shared between steps of one Run or Upgrade.
type run struct {
	*Installer
	start time.Time
	dir   string
	kube  kubeAPI
	tag   string
	// version is the revision annotation of the artifact: the version
	// without the dev-<unix> suffix of the tag, so that the same content
	// pushed under two dev tags keeps one digest.
	version string
	// auth holds the registry credentials of step 5 (nil for the k3d registry).
	auth authn.Authenticator
	// digest, operatorDigest and apiDigest are the sha256 digests pushed in step 5.
	digest, operatorDigest, apiDigest string
	// upToDate is set by Upgrade when Flux already applied the pushed digest.
	upToDate bool
	st       *state.Cluster
	// models are the served names of the shared ModelDeployments of the
	// staged tree: the allowedModels of the default Tenant.
	models []string
	// modelFailureShown is set once the init-container failure has been printed.
	modelFailureShown bool
}

// Run executes the nine installation steps, saves the cluster state and prints a summary.
func (i *Installer) Run(ctx context.Context) (*state.Cluster, error) {
	cfg := i.Cfg
	r := &run{Installer: i, start: i.Deps.Now(), dir: state.Dir(cfg.Name)}
	r.tag = tag(cfg.PlatformCore.Version, i.Version, r.start)
	r.version = version(cfg.PlatformCore.Version, i.Version)
	r.st = &state.Cluster{
		Name:         cfg.Name,
		Profile:      string(cfg.Profile),
		Domain:       cfg.Domain,
		Kubeconfig:   filepath.Join(r.dir, "kubeconfig"),
		CACertPath:   filepath.Join(r.dir, "ca.crt"),
		AdminKeyPath: filepath.Join(r.dir, "admin.key"),
		Tenant:       defaultTenant,
		Endpoints: map[string]string{
			"api":     cfg.BaseURL("api"),
			"auth":    cfg.BaseURL("auth"),
			"grafana": cfg.BaseURL("grafana"),
			"chat":    cfg.BaseURL("chat"),
		},
		PlatformCoreVersion: r.tag,
		InstalledAt:         r.start,
		Config:              cfg,
	}
	if r.cloud() {
		// The cluster is provided; the certificates come from Let's Encrypt:
		// ca.crt holds the staging roots, and no file is needed in prod
		// (system roots).
		r.st.Kubeconfig = cfg.Kubeconfig
		r.st.Registry = cfg.RegistryPath()
		if cfg.TLS.Issuer != config.TLSIssuerStaging {
			r.st.CACertPath = ""
		}
	}
	// A re-run keeps the upgrade history of the cluster.
	prev, err := state.Load(cfg.Name)
	switch {
	case err == nil:
		r.st.Upgrades = prev.Upgrades
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}

	registryStep := step{label: "Registre k3d " + cfg.Registry.Name, fn: r.registry}
	clusterStep := step{label: "Cluster k3d " + cfg.Name, fn: r.cluster}
	if r.cloud() {
		// No k3d: the registry and the cluster are provided.
		registryStep = step{label: "Registre " + cfg.RegistryPath(), skip: yes, skipWhy: "profil cloud : registre fourni"}
		clusterStep = step{label: "Cluster " + cfg.Name, skip: yes, skipWhy: "profil cloud : cluster fourni, kubeconfig " + cfg.Kubeconfig}
	}
	err = r.runSteps(ctx, []step{
		{label: "Vérifications préalables", fn: r.preflight},
		registryStep,
		clusterStep,
		{label: "Installation de Flux", fn: r.installFlux},
		{label: "Publication des artefacts " + r.tag, fn: r.publish},
		{label: "Secrets et variables du cluster", fn: r.secretsAndVars},
		{label: "Amorçage de Flux", fn: r.bootstrap},
		{label: "Réconciliation de la plateforme", fn: r.reconcile},
		{label: "Locataire par défaut et clé d'administration", fn: r.tenantsKeyAndChat},
	})
	if err != nil {
		return nil, err
	}

	elapsed := r.elapsed()
	r.st.InstallSeconds = elapsed.Seconds()
	if err := state.Save(r.st); err != nil {
		return nil, err
	}
	r.summary(elapsed)
	return r.st, nil
}

// step is one numbered step of Run or Upgrade; skip, when set and true at
// the time the step comes, prints the step as skipped (because of skipWhy,
// "déjà à jour" when empty) instead of running it.
type step struct {
	label   string
	fn      func(context.Context) error
	skip    func() bool
	skipWhy string
}

func yes() bool { return true }

// runSteps runs steps in order, printing "[n/total] label (mm:ss)" before
// each, and stops at the first error, wrapped with its step number.
func (r *run) runSteps(ctx context.Context, steps []step) error {
	total := len(steps)
	for n, s := range steps {
		if s.skip != nil && s.skip() {
			why := s.skipWhy
			if why == "" {
				why = "déjà à jour"
			}
			r.printf("[%d/%d] %s : ignorée (%s)\n", n+1, total, s.label, why)
			continue
		}
		r.printf("[%d/%d] %s (%s)\n", n+1, total, s.label, mmss(r.elapsed()))
		if err := s.fn(ctx); err != nil {
			return fmt.Errorf("étape %d/%d (%s) : %w", n+1, total, s.label, err)
		}
	}
	return nil
}

func (r *run) printf(format string, a ...any) { _, _ = fmt.Fprintf(r.Deps.Out, format, a...) }

func (r *run) elapsed() time.Duration { return r.Deps.Now().Sub(r.start).Truncate(time.Second) }

func (r *run) summary(elapsed time.Duration) {
	st := r.st
	var caLine, cacert string
	switch {
	case st.CACertPath == "":
		caLine = "Certificats    : Let's Encrypt (racines du système)\n"
	case r.cloud():
		caLine = "Certificat CA : " + st.CACertPath + " (racines Let's Encrypt staging, non reconnues publiquement)\n"
		cacert = "--cacert " + st.CACertPath + " "
	default:
		caLine = "Certificat CA : " + st.CACertPath + "\n"
		cacert = "--cacert " + st.CACertPath + " "
	}
	r.printf(`
Points d'accès :
  API (compatible OpenAI) : %s
  Keycloak                : %s
  Grafana                 : %s
  Interface de chat       : %s
%sClé admin     : %s

Exemple :
  curl %s%s/v1/chat/completions \
    -H "Authorization: Bearer $(cat %s)" -H 'Content-Type: application/json' \
    -d '{"model":"chat-default","messages":[{"role":"user","content":"Dis bonjour en un mot."}],"max_tokens":16}'

Keycloak (SSO Grafana et interface de chat) : utilisateur admin, mot de passe affiché par « jazo status --show-secrets ».

Installation terminée en %s
`, st.Endpoints["api"], st.Endpoints["auth"], st.Endpoints["grafana"], st.Endpoints["chat"], caLine, st.AdminKeyPath,
		cacert, st.Endpoints["api"], st.AdminKeyPath, minSec(elapsed))
}

// tag returns the artifact tag (ADR 0002): the configured version, else the
// binary version; development builds get dev-<unix time> so Flux re-pulls.
func tag(cfgVersion, binaryVersion string, now time.Time) string {
	v := version(cfgVersion, binaryVersion)
	if v == "dev" || strings.HasSuffix(v, "-dirty") {
		return "dev-" + strconv.FormatInt(now.Unix(), 10)
	}
	return v
}

// version is the configured version, else the binary version, else "dev".
func version(cfgVersion, binaryVersion string) string {
	switch {
	case cfgVersion != "":
		return cfgVersion
	case binaryVersion != "":
		return binaryVersion
	}
	return "dev"
}

// digestOf returns the "sha256:..." part of "<repo>@sha256:..." or of a
// Flux revision "<tag>@sha256:..."; a bare digest is returned as is.
func digestOf(ref string) string { return ref[strings.LastIndex(ref, "@")+1:] }

func mmss(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

func minSec(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}

// indent prefixes every write with two spaces (sub-step output).
type indent struct{ w io.Writer }

func (i indent) Write(p []byte) (int, error) {
	if _, err := io.WriteString(i.w, "  "+string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}
