// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/flux"
	"jazo.ai/platform/internal/kube"
	"jazo.ai/platform/internal/state"
)

const (
	operatorNamespace  = "jazo-product"
	operatorDeployment = "jazo-operator"
	// envoyServiceSelector finds the Envoy Service of the Gateway jazo, as
	// the installer does (internal/installer).
	envoyServiceSelector = "gateway.envoyproxy.io/owning-gateway-name=jazo,gateway.envoyproxy.io/owning-gateway-namespace=jazo-gateway"
	// phaseRunning is the phase of a ModelDeployment that serves.
	phaseRunning = "Running"
	// listed is the number of objects a result names before « … ».
	listed = 5
	// detailMax bounds the text of an error repeated in a result.
	detailMax = 240
)

// FluxWait bounds the wait of the flux check for the objects Flux is
// reconciling: a pass takes a few seconds, and an object that found a
// dependency in its pass tries again 30 s later.
const FluxWait = 60 * time.Second

// fluxWait and fluxPoll are that wait and the delay between two listings
// (variables for the tests).
var (
	fluxWait = FluxWait
	fluxPoll = 2 * time.Second
)

var (
	certificateGVR     = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	modelDeploymentGVR = schema.GroupVersionResource{Group: "jazo.ai", Version: "v1alpha1", Resource: "modeldeployments"}
)

// state checks the files the other checks and the CLI rely on.
func (r *run) state(context.Context) Result {
	st := r.env.State
	if st == nil {
		return failed("état local illisible", "relancer « jazo install »")
	}
	var problems []string
	fix := fmt.Sprintf("restaurer %s depuis sa sauvegarde, ou relancer « jazo install »", state.Dir(st.Name))
	switch {
	case st.Kubeconfig == "":
		problems = append(problems, "kubeconfig non enregistré")
	case !exists(st.Kubeconfig):
		problems = append(problems, "kubeconfig absent ("+st.Kubeconfig+")")
	}
	switch info, err := os.Stat(st.AdminKeyPath); {
	case st.AdminKeyPath == "":
		problems = append(problems, "clé administrateur non enregistrée")
	case err != nil:
		problems = append(problems, "clé administrateur absente ("+st.AdminKeyPath+")")
	case info.Mode().Perm()&0o077 != 0:
		problems = append(problems, fmt.Sprintf("clé administrateur lisible par d'autres comptes (mode %04o)", info.Mode().Perm()))
		if len(problems) == 1 {
			fix = "chmod 600 " + st.AdminKeyPath
		}
	}
	if st.CACertPath != "" && !exists(st.CACertPath) {
		problems = append(problems, "autorité de certification absente ("+st.CACertPath+")")
	}
	if len(problems) > 0 {
		return failed(strings.Join(problems, " ; "), fix)
	}
	return passed("état local lisible : profil %s, domaine %s, platform-core %s", orUnknown(st.Profile), orUnknown(st.Domain), orUnknown(st.PlatformCoreVersion))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// kubernetes checks that the API server answers and records its version.
func (r *run) kubernetes(ctx context.Context) Result {
	kc := r.env.Kube
	if kc == nil || kc.Typed == nil {
		r.setKubeDown()
		cause := "aucun client Kubernetes"
		if r.env.KubeError != nil {
			cause = short(r.env.KubeError)
		}
		return failed("kubeconfig inutilisable : "+cause, "voir le contrôle state : le kubeconfig est celui de l'état local ; le restaurer ou relancer « jazo install »")
	}
	v, err := bounded(ctx, func() (*version.Info, error) { return kc.Typed.Discovery().ServerVersion() })
	if err != nil {
		r.setKubeDown()
		return failed("API Kubernetes injoignable : "+short(err), "vérifier que le cluster est démarré et joignable depuis ce poste (kubectl get nodes avec le kubeconfig de l'état local)")
	}
	r.env.Facts.setKubernetesVersion(v.GitVersion)
	return passed("API joignable, Kubernetes %s", orUnknown(v.GitVersion))
}

// st is the state of the run, never nil: an empty one when the run has none.
func (r *run) st() *state.Cluster {
	if r.env.State == nil {
		return &state.Cluster{}
	}
	return r.env.State
}

// kubeDownDetail is what a check that needs the cluster says when the
// kubernetes check found the API out of reach.
const kubeDownDetail = "API Kubernetes injoignable (voir le contrôle kubernetes)"

func (r *run) setKubeDown() {
	r.mu.Lock()
	r.kubeDown = true
	r.mu.Unlock()
	// The round trip reads it there: one cause, one failure.
	r.env.Facts.setKubeDown()
}

// cluster returns the client of the checks that read the cluster, or the
// result to give when the kubernetes check found the API down.
func (r *run) cluster() (*kube.Client, *Result) {
	r.mu.Lock()
	down := r.kubeDown
	r.mu.Unlock()
	if down || r.env.Kube == nil {
		res := skipped(kubeDownDetail)
		return nil, &res
	}
	return r.env.Kube, nil
}

// flux checks that every Kustomization and HelmRelease is ready, at the
// platform-core version of the state.
//
// Flux reconciles every object again at each interval: for the time of its
// pass an object is not Ready (Progressing), and so is an object that depends
// on it (DependencyNotReady), on a healthy platform too. One listing would
// refuse such a platform at random, so the check lists again until each
// object has been seen ready once, for FluxWait at most. An object that is
// not ready for any other reason fails the check at once.
func (r *run) flux(ctx context.Context) Result {
	kc, down := r.cluster()
	if down != nil {
		return *down
	}
	want := r.st().PlatformCoreVersion
	// ready holds each object as it was when a listing showed it ready.
	ready := map[string]flux.Status{}
	start := time.Now()
	for {
		statuses, err := listFlux(ctx, kc)
		if err != nil {
			return failed(short(err), "vérifier que Flux est installé (kubectl -n flux-system get pods) ; relancer « jazo upgrade »")
		}
		if len(statuses) == 0 {
			return failed("aucune Kustomization ni HelmRelease : Flux n'a rien appliqué", "relancer « jazo install »")
		}
		var notReady, reconciling, behind []string
		broken := false
		for _, s := range statuses {
			name := s.Kind + " " + s.Namespace + "/" + s.Name
			if s.Ready {
				ready[name] = s
			}
			seen, wasReady := ready[name]
			switch {
			case !s.Ready && !s.Reconciling():
				broken = true
				notReady = append(notReady, name+" ("+s.Reason+")")
			case !wasReady:
				reconciling = append(reconciling, name+" ("+s.Reason+")")
				notReady = append(notReady, name+" ("+s.Reason+")")
			case !seen.AtRevision(want):
				behind = append(behind, name+" ("+orUnknown(seen.Revision)+")")
			}
		}
		waited := time.Since(start)
		switch {
		case broken:
			return failed(fmt.Sprintf("%d objet(s) Flux sur %d pas prêt(s) : %s", len(notReady), len(statuses), firsts(notReady)), "lire « jazo status » ; flux reconcile ou « jazo upgrade » après correction")
		case len(reconciling) > 0 && waited >= fluxWait:
			return failed(fmt.Sprintf("%d objet(s) Flux sur %d encore en réconciliation après %s : %s", len(reconciling), len(statuses), seconds(fluxWait), firsts(reconciling)),
				"attendre la fin de la réconciliation (jazo status), puis relancer « jazo verify »")
		case len(reconciling) > 0:
			select {
			case <-ctx.Done():
				return failed(fmt.Sprintf("%d objet(s) Flux sur %d encore en réconciliation : %s", len(reconciling), len(statuses), firsts(reconciling)),
					"attendre la fin de la réconciliation (jazo status), puis relancer « jazo verify »")
			case <-time.After(fluxPoll):
			}
			continue
		case len(behind) > 0:
			return failed(fmt.Sprintf("%d Kustomization(s) pas à la révision %s : %s", len(behind), want, firsts(behind)), "attendre la fin de la réconciliation (jazo status) ou relancer « jazo upgrade »")
		case want == "":
			return passed("%d objets Flux prêts (révision non enregistrée dans l'état local)", len(statuses))
		}
		return passed("%d objets Flux prêts, révision %s", len(statuses), want)
	}
}

// listFlux reads the Flux objects within the delay of one request.
func listFlux(ctx context.Context, kc *kube.Client) ([]flux.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return flux.ListStatuses(ctx, kc)
}

// certificates checks that every cert-manager Certificate is Ready.
func (r *run) certificates(ctx context.Context) Result {
	kc, down := r.cluster()
	if down != nil {
		return *down
	}
	items, found, err := list(ctx, kc, certificateGVR)
	switch {
	case err != nil:
		return failed(short(err), "lire « jazo status »")
	case !found:
		return skipped("cert-manager n'est pas installé : aucune ressource Certificate")
	case len(items) == 0:
		return skipped("aucun Certificate cert-manager")
	}
	var notReady []string
	for i := range items {
		if !conditionTrue(&items[i], "Ready") {
			notReady = append(notReady, items[i].GetNamespace()+"/"+items[i].GetName())
		}
	}
	if len(notReady) > 0 {
		return failed(fmt.Sprintf("%d certificat(s) sur %d pas prêt(s) : %s", len(notReady), len(items), firsts(notReady)),
			"kubectl -n <espace> describe certificate <nom> ; en profil cloud, vérifier le DNS public et l'émetteur (tls.issuer)")
	}
	return passed("%d certificat(s) prêt(s)", len(items))
}

// operator checks that the JAZO operator is available.
func (r *run) operator(ctx context.Context) Result {
	kc, down := r.cluster()
	if down != nil {
		return *down
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	name := operatorNamespace + "/" + operatorDeployment
	d, err := kc.Typed.AppsV1().Deployments(operatorNamespace).Get(ctx, operatorDeployment, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return failed("le déploiement "+name+" n'existe pas", "relancer « jazo upgrade »")
	case err != nil:
		return failed(short(err), "lire « jazo status »")
	case d.Status.AvailableReplicas < 1:
		return failed(fmt.Sprintf("%s : aucun réplica disponible (%d attendu)", name, d.Status.Replicas),
			"kubectl -n "+operatorNamespace+" describe deployment "+operatorDeployment)
	}
	return passed("%s disponible (%d réplica)", name, d.Status.AvailableReplicas)
}

// models checks that at least one ModelDeployment serves, and names the others.
func (r *run) models(ctx context.Context) Result {
	kc, down := r.cluster()
	if down != nil {
		return *down
	}
	items, found, err := list(ctx, kc, modelDeploymentGVR)
	switch {
	case err != nil:
		return failed(short(err), "lire « jazo status »")
	case !found:
		return failed("la ressource ModelDeployment n'existe pas : l'opérateur JAZO n'est pas installé", "relancer « jazo upgrade »")
	}
	running := 0
	var others []string
	for i := range items {
		phase, _, _ := unstructured.NestedString(items[i].Object, "status", "phase")
		if phase == phaseRunning {
			running++
			continue
		}
		others = append(others, items[i].GetNamespace()+"/"+items[i].GetName()+" ("+orUnknown(phase)+")")
	}
	switch {
	case running == 0 && len(others) == 0:
		return failed("aucun modèle déployé", "déployer un modèle du catalogue : jazo model deploy <entrée> (jazo model list)")
	case running == 0:
		return failed("aucun modèle en phase Running : "+firsts(others), "lire « jazo model list » et « jazo status »")
	case len(others) > 0:
		return warned(fmt.Sprintf("%d modèle(s) en phase Running ; hors service : %s", running, firsts(others)), "lire « jazo model list » et « jazo status »")
	}
	return passed("%d modèle(s) en phase Running", running)
}

// loadBalancer checks, in the cloud profile, that the Envoy Service holds the
// reserved IP address of the configuration.
func (r *run) loadBalancer(ctx context.Context) Result {
	st := r.st()
	if st.Profile != string(config.ProfileCloud) {
		return skipped("sans objet hors du profil cloud")
	}
	if st.Config == nil || st.Config.LoadBalancerIP == "" {
		return skipped("l'état local ne donne pas l'adresse IP réservée")
	}
	kc, down := r.cluster()
	if down != nil {
		return *down
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	want := st.Config.LoadBalancerIP
	fix := "vérifier la zone de l'IP réservée et l'EnvoyProxy jazo-cloud (kubectl get svc -A -l " + envoyServiceSelector + ")"
	found, ip, err := kc.ServiceLoadBalancerIP(ctx, envoyServiceSelector)
	switch {
	case err != nil:
		return failed(short(err), fix)
	case !found:
		return failed("aucun Service Envoy pour la Gateway jazo", "lire « jazo status » ; relancer « jazo upgrade »")
	case ip == "":
		return failed("le load balancer n'a pas encore d'adresse (attendue : "+want+")", fix)
	case ip != want:
		return failed(fmt.Sprintf("le load balancer a l'adresse %s, attendue : %s", ip, want), fix)
	}
	return passed("load balancer à l'adresse réservée %s", ip)
}

// list reads every object of gvr; found is false when the cluster does not
// serve the resource.
func list(ctx context.Context, kc *kube.Client, gvr schema.GroupVersionResource) (items []unstructured.Unstructured, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	l, err := kc.Dynamic.Resource(gvr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	switch {
	case apierrors.IsNotFound(err) || meta.IsNoMatchError(err):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("lecture des %s : %w", gvr.Resource, err)
	}
	return l.Items, true, nil
}

// conditionTrue reports whether the status condition typ of o is True.
func conditionTrue(o *unstructured.Unstructured, typ string) bool {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == typ {
			return m["status"] == "True"
		}
	}
	return false
}

// bounded runs call, which takes no context, for at most requestTimeout.
func bounded[T any](ctx context.Context, call func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	type outcome struct {
		v   T
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := call()
		done <- outcome{v, err}
	}()
	select {
	case o := <-done:
		return o.v, o.err
	case <-ctx.Done():
		var zero T
		return zero, fmt.Errorf("aucune réponse en %s", requestTimeout)
	}
}

// firsts joins the first names, and counts the others.
func firsts(names []string) string {
	if len(names) <= listed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s… (et %d autres)", strings.Join(names[:listed], ", "), len(names)-listed)
}

// short is the text of err on one line, bounded.
func short(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if utf8.RuneCountInString(s) > detailMax {
		s = string([]rune(s)[:detailMax]) + "…"
	}
	return s
}

func orUnknown(s string) string {
	if s == "" {
		return "inconnu"
	}
	return s
}
