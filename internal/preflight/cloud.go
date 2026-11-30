// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

// Checks of the cloud profile: the cluster is provided (kubeconfig), the
// domain points at the reserved load balancer IP, the registry is private.

import (
	"context"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilversion "k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"jazo.ai/platform/internal/artifact"
	"jazo.ai/platform/internal/config"
)

// minKubernetes is the oldest Kubernetes version the cloud profile supports.
const minKubernetes = "1.35.0"

// defaultClassAnnotation marks the default StorageClass.
const defaultClassAnnotation = "storageclass.kubernetes.io/is-default-class"

// CloudEnv holds the collaborators of the cloud checks; DefaultCloudEnv
// wires the real ones.
type CloudEnv struct {
	NewKube      func(kubeconfig string) (kubernetes.Interface, error)
	LookupHost   func(ctx context.Context, host string) ([]string, error)
	PingRegistry func(ctx context.Context, repo string, auth authn.Authenticator) error
}

// DefaultCloudEnv returns the production collaborators.
func DefaultCloudEnv() CloudEnv {
	return CloudEnv{
		NewKube: func(kubeconfig string) (kubernetes.Interface, error) {
			rc, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
			if err != nil {
				return nil, err
			}
			rc.Timeout = 15 * time.Second
			return kubernetes.NewForConfig(rc)
		},
		LookupHost:   net.DefaultResolver.LookupHost,
		PingRegistry: artifact.Ping,
	}
}

// cloudChecker shares the Kubernetes client between the checks: the
// kubeconfig check builds it, the others report "non vérifié" without it.
type cloudChecker struct {
	cfg    *config.Config
	env    CloudEnv
	client kubernetes.Interface
	server string
}

// CloudChecks returns the checks of the cloud profile, in order.
func CloudChecks(cfg *config.Config, env CloudEnv) []Check {
	c := &cloudChecker{cfg: cfg, env: env}
	checks := []Check{c.kubeconfig, c.version, c.nodes, c.gpu, c.storageClass, c.clusterAdmin, c.dns, c.registry}
	if cfg.Registry.PullAuth.CredentialsFile != "" {
		checks = append(checks, c.registryPullCredentials)
	}
	if cfg.TLS.Mode == config.TLSModeDNS01 {
		checks = append(checks, c.dnsCredentials)
	}
	return checks
}

func (c *cloudChecker) unchecked(name string) Result {
	return Result{Name: name, Message: "non vérifié : API Kubernetes injoignable", Fix: "corrigez d'abord le contrôle kubeconfig"}
}

func (c *cloudChecker) kubeconfig(context.Context) Result {
	const name = "kubeconfig"
	path := c.cfg.Kubeconfig
	fix := "vérifiez « kubeconfig » dans jazo.yaml : le chemin du fichier kubeconfig du cluster, tel que le fournit votre hébergeur"
	f, err := os.Open(path) //nolint:gosec // user-supplied kubeconfig path
	if err != nil {
		return Result{Name: name, Message: "kubeconfig " + path + " illisible : " + err.Error(), Fix: fix}
	}
	_ = f.Close()
	client, err := c.env.NewKube(path)
	if err != nil {
		return Result{Name: name, Message: "API Kubernetes inutilisable avec " + path + " : " + err.Error(), Fix: fix}
	}
	v, err := client.Discovery().ServerVersion()
	if err != nil {
		return Result{Name: name, Message: "API Kubernetes injoignable avec " + path + " : " + err.Error(),
			Fix: "vérifiez que le cluster existe et que son API est joignable depuis ce poste"}
	}
	c.client, c.server = client, v.GitVersion
	return Result{Name: name, OK: true, Message: "API joignable (" + path + ")"}
}

func (c *cloudChecker) version(context.Context) Result {
	const name = "k8s-version"
	if c.client == nil {
		return c.unchecked(name)
	}
	v, err := utilversion.ParseGeneric(c.server)
	if err != nil {
		return Result{Name: name, Message: fmt.Sprintf("version de Kubernetes %q illisible : %v", c.server, err)}
	}
	if !v.AtLeast(utilversion.MustParseGeneric(minKubernetes)) {
		return Result{Name: name, Message: fmt.Sprintf("Kubernetes %s : version 1.35 ou plus récente requise", c.server),
			Fix: "mettez le cluster à niveau"}
	}
	return Result{Name: name, OK: true, Message: "Kubernetes " + c.server}
}

func (c *cloudChecker) nodes(ctx context.Context) Result {
	const name = "nodes"
	if c.client == nil {
		return c.unchecked(name)
	}
	list, err := c.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Result{Name: name, Message: "lecture des nœuds impossible : " + err.Error()}
	}
	ready := 0
	for _, n := range list.Items {
		for _, cond := range n.Status.Conditions {
			if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
				ready++
			}
		}
	}
	if ready == 0 {
		return Result{Name: name, Message: fmt.Sprintf("aucun nœud Ready (%d nœud(s))", len(list.Items)),
			Fix: "attendez que le pool de nœuds soit prêt (kubectl get nodes)"}
	}
	return Result{Name: name, OK: true, Message: fmt.Sprintf("%d nœud(s) Ready", ready)}
}

// gpuResource is the extended resource the NVIDIA device plugin advertises.
const gpuResource corev1.ResourceName = "nvidia.com/gpu"

// gpu warns, never fails, when no node offers a GPU: vLLM models then wait
// (Pending/NoGPUNode) until a GPU node joins.
func (c *cloudChecker) gpu(ctx context.Context) Result {
	const name = "gpu"
	// Every path is a warning: this check never fails the preflight.
	if c.client == nil {
		return Result{Name: name, OK: true, Warn: true, Message: "non vérifié : API Kubernetes injoignable", Fix: "corrigez d'abord le contrôle kubeconfig"}
	}
	list, err := c.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Result{Name: name, OK: true, Warn: true, Message: "lecture des nœuds impossible : " + err.Error()}
	}
	gpus := 0
	for i := range list.Items {
		if q, ok := list.Items[i].Status.Allocatable[gpuResource]; ok && !q.IsZero() {
			gpus++
		}
	}
	if gpus == 0 {
		return Result{Name: name, OK: true, Warn: true, Message: "aucun nœud GPU : les modèles vLLM resteront en attente",
			Fix: "sans effet pour les modèles llama.cpp ; pour vLLM, ajoutez un nœud GPU au cluster"}
	}
	return Result{Name: name, OK: true, Message: fmt.Sprintf("%d nœud(s) GPU", gpus)}
}

func (c *cloudChecker) storageClass(ctx context.Context) Result {
	const name = "storage-class"
	if c.client == nil {
		return c.unchecked(name)
	}
	list, err := c.client.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Result{Name: name, Message: "lecture des classes de stockage impossible : " + err.Error()}
	}
	for _, sc := range list.Items {
		if sc.Annotations[defaultClassAnnotation] == "true" {
			return Result{Name: name, OK: true, Message: "classe par défaut " + sc.Name}
		}
	}
	return Result{Name: name, Message: "aucune classe de stockage par défaut",
		Fix: "annotez une StorageClass avec " + defaultClassAnnotation + "=true"}
}

func (c *cloudChecker) clusterAdmin(ctx context.Context) Result {
	const name = "cluster-admin"
	if c.client == nil {
		return c.unchecked(name)
	}
	review := &authzv1.SelfSubjectAccessReview{Spec: authzv1.SelfSubjectAccessReviewSpec{
		ResourceAttributes: &authzv1.ResourceAttributes{Verb: "*", Group: "*", Resource: "*"},
	}}
	got, err := c.client.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
	if err != nil {
		return Result{Name: name, Message: "vérification des droits impossible : " + err.Error()}
	}
	if !got.Status.Allowed {
		return Result{Name: name, Message: "droits insuffisants : l'installation exige cluster-admin (kubectl auth can-i '*' '*')",
			Fix: "utilisez un kubeconfig administrateur du cluster"}
	}
	return Result{Name: name, OK: true, Message: "droits cluster-admin"}
}

// dnsHosts are the hosts of the platform that must reach the load balancer
// by name: one certificate (http01) or one HTTPS listener each.
var dnsHosts = []string{"api", "console"}

func (c *cloudChecker) dns(ctx context.Context) Result {
	var hosts []string
	for _, h := range dnsHosts {
		r := c.dnsHost(ctx, h+"."+c.cfg.Domain)
		if !r.OK {
			return r
		}
		hosts = append(hosts, h+"."+c.cfg.Domain)
	}
	return Result{Name: "dns", OK: true, Message: strings.Join(hosts, ", ") + " → " + c.cfg.LoadBalancerIP}
}

func (c *cloudChecker) dnsHost(ctx context.Context, host string) Result {
	const name = "dns"
	fix := "faites pointer *." + c.cfg.Domain + " sur " + c.cfg.LoadBalancerIP + " (un enregistrement générique, ou un par nom : api, auth, chat, console, grafana)"
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := c.env.LookupHost(lctx, host)
	if err != nil {
		return Result{Name: name, Message: host + " ne se résout pas : " + err.Error(), Fix: fix}
	}
	// Every address (A and AAAA) must be the reserved IP: a client, or Let's
	// Encrypt, may pick any of them.
	var others []string
	for _, ip := range ips {
		if ip != c.cfg.LoadBalancerIP {
			others = append(others, ip)
		}
	}
	switch {
	case !slices.Contains(ips, c.cfg.LoadBalancerIP):
		return Result{Name: name, Message: fmt.Sprintf("%s se résout en %s, pas en %s (loadBalancerIP)", host, strings.Join(ips, ", "), c.cfg.LoadBalancerIP), Fix: fix}
	case len(others) > 0:
		return Result{Name: name, Message: fmt.Sprintf("%s se résout aussi en %s : seule %s (loadBalancerIP) est attendue", host, strings.Join(others, ", "), c.cfg.LoadBalancerIP),
			Fix: "supprimez les autres enregistrements A/AAAA de " + host + " ; " + fix}
	}
	return Result{Name: name, OK: true, Message: host + " → " + c.cfg.LoadBalancerIP}
}

func (c *cloudChecker) registry(ctx context.Context) Result {
	const name = "registry"
	repo := c.cfg.RegistryPath() + "/jazo/platform-core"
	password, err := c.cfg.RegistryPassword()
	if err != nil {
		return Result{Name: name, Message: err.Error(),
			Fix: "exportez " + c.cfg.Registry.Auth.PasswordEnv + " : la clé secrète autorisée à pousser dans le registre"}
	}
	auth := &authn.Basic{Username: c.cfg.Registry.Auth.User, Password: password}
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.env.PingRegistry(lctx, repo, auth); err != nil {
		return Result{Name: name, Message: c.cfg.RegistryPath() + " : " + strings.ReplaceAll(err.Error(), password, "***"),
			Fix: "vérifiez " + c.cfg.Registry.Auth.PasswordEnv + " (clé expirée ou révoquée ?) et registry.host/namespace"}
	}
	return Result{Name: name, OK: true, Message: c.cfg.RegistryPath() + " joignable, identifiants acceptés"}
}

// registryPullCredentials checks that the pull key file of registry.pullAuth
// is readable and complete; the key itself is used by the cluster only.
func (c *cloudChecker) registryPullCredentials(context.Context) Result {
	const name = "registry-pull-credentials"
	if _, _, err := c.cfg.RegistryPullCredentials(); err != nil {
		return Result{Name: name, Message: err.Error(),
			Fix: "registry.pullAuth.credentialsFile doit contenir SCW_ACCESS_KEY et SCW_SECRET_KEY (clé limitée à ContainerRegistryReadOnly), une par ligne, au format NOM=valeur"}
	}
	return Result{Name: name, OK: true, Message: "clé de tirage du registre lue dans " + c.cfg.Registry.PullAuth.CredentialsFile}
}

func (c *cloudChecker) dnsCredentials(context.Context) Result {
	const name = "dns-credentials"
	if _, err := config.ReadDNSCredentials(c.cfg.DNS.CredentialsFile); err != nil {
		return Result{Name: name, Message: err.Error(),
			Fix: "dns.credentialsFile doit contenir SCW_ACCESS_KEY et SCW_SECRET_KEY (clé avec DomainsDNSFullAccess), une par ligne, au format NOM=valeur"}
	}
	return Result{Name: name, OK: true, Message: "identifiants DNS-01 lus dans " + c.cfg.DNS.CredentialsFile}
}
