// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

// Cloud profile: the cluster and the registry are provided (kubeconfig,
// registry host/namespace with credentials from the environment), the
// gateway is exposed by a cloud load balancer on a reserved IP and the
// certificates come from Let's Encrypt.

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	corev1 "k8s.io/api/core/v1"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/k3d"
	"jazo.ai/platform/internal/secrets"
	"jazo.ai/platform/internal/state"
)

// letsEncryptStagingPEM holds the Let's Encrypt staging roots: with
// tls.issuer staging, the installer trusts them (and only them) to reach
// the platform.
//
//go:embed letsencrypt-staging.pem
var letsEncryptStagingPEM []byte

func (r *run) cloud() bool { return r.Cfg.Profile == config.ProfileCloud }

// pushHost is the registry (host[/path]) the installer pushes to.
func (r *run) pushHost() string {
	if r.cloud() {
		return r.Cfg.RegistryPath()
	}
	return k3d.RegistryHostAddr(r.Cfg.Registry.Port)
}

// pullHost is the same registry as seen from inside the cluster.
func (r *run) pullHost() string {
	if r.cloud() {
		return r.Cfg.RegistryPath()
	}
	return k3d.RegistryInClusterHost(r.Cfg.Registry.Name)
}

// registryAuth returns the registry credentials: none for the local k3d
// registry, registry.auth.user and the password read from
// registry.auth.passwordEnv in cloud.
func (r *run) registryAuth() (authn.Authenticator, error) {
	if !r.cloud() {
		return nil, nil
	}
	password, err := r.Cfg.RegistryPassword()
	if err != nil {
		return nil, err
	}
	return &authn.Basic{Username: r.Cfg.Registry.Auth.User, Password: password}, nil
}

// connect builds the Kubernetes client of the provided cluster (cloud: no
// k3d step does it).
func (r *run) connect() error {
	if r.kube != nil {
		return nil
	}
	k, err := r.Deps.NewKube(r.st.Kubeconfig)
	if err != nil {
		return fmt.Errorf("connexion au cluster (kubeconfig %s) : %w", r.st.Kubeconfig, err)
	}
	r.kube = k
	return nil
}

// credentialSecrets creates or updates the Secrets holding credentials that
// come from outside the cluster: the registry pull secret in flux-system,
// jazo-product and jazo-console, and the DNS-01 key in dns01. Unlike the generated platform
// secrets (never overwritten), they follow a rotation of the source: a
// re-run after the registry key expired repairs the pulls (Review Focus 4).
// With registry.pullAuth the pull secret holds its read-only key: the push
// password of registry.auth never enters the cluster.
func (r *run) credentialSecrets(ctx context.Context) error {
	user, password, err := r.Cfg.RegistryPullCredentials()
	if err != nil {
		return err
	}
	dcj, err := dockerConfigJSON(r.Cfg.Registry.Host, user, password)
	if err != nil {
		return err
	}
	origin := r.Cfg.Registry.Host
	if f := r.Cfg.Registry.PullAuth.CredentialsFile; f != "" {
		origin += ", clé de tirage " + f
	}
	for _, ns := range []string{fluxNamespace, secrets.ProductNamespace, consoleNamespace} {
		change, err := r.kube.ApplyCredentialSecret(ctx, ns, registrySecret, corev1.SecretTypeDockerConfigJson,
			map[string][]byte{corev1.DockerConfigJsonKey: dcj})
		if err != nil {
			return err
		}
		r.printf("  Secret %s/%s (registre %s) : %s\n", ns, registrySecret, origin, change)
	}
	if r.Cfg.TLS.Mode != config.TLSModeDNS01 {
		return nil
	}
	creds, err := config.ReadDNSCredentials(r.Cfg.DNS.CredentialsFile)
	if err != nil {
		return err
	}
	change, err := r.kube.ApplyCredentialSecret(ctx, dnsSecretNamespace, dnsSecretName, corev1.SecretTypeOpaque, map[string][]byte{
		"SCW_ACCESS_KEY": []byte(creds.AccessKey),
		"SCW_SECRET_KEY": []byte(creds.SecretKey),
	})
	if err != nil {
		return err
	}
	r.printf("  Secret %s/%s (DNS-01, depuis %s) : %s\n", dnsSecretNamespace, dnsSecretName, r.Cfg.DNS.CredentialsFile, change)
	return nil
}

// dockerConfigJSON renders the .dockerconfigjson of one registry.
func dockerConfigJSON(host, user, password string) ([]byte, error) {
	type entry struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Auth     string `json:"auth"`
	}
	return json.Marshal(map[string]map[string]entry{"auths": {host: {
		Username: user,
		Password: password,
		Auth:     base64.StdEncoding.EncodeToString([]byte(user + ":" + password)),
	}}})
}

// lbError is the failure of a load balancer that did not get the reserved
// IP; lastErr, when not nil, is the last error reading the Service.
func (r *run) lbError(got string, lastErr error) error {
	if got == "" {
		got = "aucune"
	}
	msg := fmt.Sprintf("le load balancer n'a pas l'IP attendue %s (obtenue : %s) ; vérifiez la zone de l'IP réservée et l'EnvoyProxy jazo-cloud (kubectl get svc -A -l %s)",
		r.Cfg.LoadBalancerIP, got, envoyServiceSelector)
	if lastErr != nil {
		msg += fmt.Sprintf(" ; dernière erreur de lecture du Service : %v", lastErr)
	}
	return errors.New(msg)
}

func (r *run) lbWait() LBWait {
	w := r.Deps.LBWait
	if w.Interval == 0 {
		w.Interval = lbPollInterval
	}
	if w.Timeout == 0 {
		w.Timeout = lbTimeout
	}
	return w
}

// loadBalancerWatch returns a WaitReady poll hook (cloud): it stops the
// wait as soon as the Envoy Service has an IP other than loadBalancerIP, or
// none lbWait().Timeout after it appeared, instead of letting Let's Encrypt
// fail without explanation (Review Focus 1). Read errors are ignored.
func (r *run) loadBalancerWatch(ctx context.Context) func([]flux.Status) error {
	var since time.Time
	return func([]flux.Status) error {
		found, ip, err := r.kube.ServiceLoadBalancerIP(ctx, envoyServiceSelector)
		if err != nil || !found || ip == r.Cfg.LoadBalancerIP {
			return nil
		}
		if ip != "" {
			return r.lbError(ip, nil)
		}
		now := r.Deps.Now()
		if since.IsZero() {
			since = now
		} else if now.Sub(since) >= r.lbWait().Timeout {
			return r.lbError("", nil)
		}
		return nil
	}
}

// waitLoadBalancer waits (at most lbWait().Timeout) for the Envoy Service of
// the Gateway to report loadBalancerIP; another IP fails at once.
func (r *run) waitLoadBalancer(ctx context.Context) error {
	w := r.lbWait()
	var got string
	var mismatch bool
	var lastErr error
	err := poll(ctx, w.Interval, w.Timeout, func() (bool, error) {
		found, ip, err := r.kube.ServiceLoadBalancerIP(ctx, envoyServiceSelector)
		lastErr = err
		if err != nil || !found {
			return false, nil
		}
		got = ip
		mismatch = ip != "" && ip != r.Cfg.LoadBalancerIP
		return ip == r.Cfg.LoadBalancerIP || mismatch, nil
	})
	switch {
	case errors.Is(err, errPollTimeout) || mismatch:
		return r.lbError(got, lastErr)
	case err != nil:
		return err
	}
	r.printf("  load balancer : %s\n", got)
	return nil
}

// writeTrustedCA writes ca.crt: the local CA of the cluster (local), the
// Let's Encrypt staging roots (cloud, staging); nothing in cloud prod.
func (r *run) writeTrustedCA(ctx context.Context) error {
	if r.cloud() {
		if r.st.CACertPath == "" {
			return nil
		}
		return state.WriteSecretFile(r.st.CACertPath, letsEncryptStagingPEM)
	}
	ca, err := r.kube.ReadSecretKey(ctx, "cert-manager", "jazo-local-ca", "tls.crt")
	if err != nil {
		return err
	}
	return state.WriteSecretFile(r.st.CACertPath, ca)
}

// trustedCA returns the content of ca.crt, nil when the state has none
// (system roots).
func (r *run) trustedCA() ([]byte, error) {
	if r.st.CACertPath == "" {
		return nil, nil
	}
	return os.ReadFile(r.st.CACertPath)
}
