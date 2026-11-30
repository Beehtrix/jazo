// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package product

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
)

// DefaultQueueTarget is the autoscaling target per replica when a request
// sets none (the default of `jazo model deploy --queue-target`).
const DefaultQueueTarget = 4

// InvalidError is a request refused by the product validation, before any
// call to the cluster.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalidf(format string, a ...any) error { return &InvalidError{Msg: fmt.Sprintf(format, a...)} }

// NameTakenError is returned by CheckNamesFree when a name is already
// declared by a ModelDeployment of another namespace.
type NameTakenError struct {
	// Name is the contested name; What is "alias" or "nom servi".
	Name, What string
	// Namespace and Object identify the ModelDeployment that declares it.
	Namespace, Object string
}

func (e *NameTakenError) Error() string {
	return fmt.Sprintf("%s %s déjà déclaré par %s/%s", e.What, e.Name, e.Namespace, e.Object)
}

// gpuFractionPattern is the schema of spec.gpu.fraction (two decimals at most).
var gpuFractionPattern = regexp.MustCompile(`^0\.[0-9]{1,2}$`)

// ValidGPUFraction reports whether f can be spec.gpu.fraction: strictly
// between 0 and 1, with two decimals at most.
func ValidGPUFraction(f string) bool {
	return gpuFractionPattern.MatchString(f) && strings.Trim(f, "0.") != ""
}

// DeployRequest is what a ModelDeployment is built from, whatever the surface
// (CLI flags, API body).
type DeployRequest struct {
	// Name is the ModelDeployment name; empty means the Model with its dots
	// replaced by dashes.
	Name string
	// Model is the catalogue entry.
	Model string
	// Tenant is the owner of a dedicated instance; Shared asks for a shared
	// one (jazo-models). Both empty means shared. Both set is refused.
	Tenant string
	Shared bool
	// GPUFraction and GPUCount are exclusive and for vLLM entries only; zero
	// values mean "not set".
	GPUFraction string
	GPUCount    int32
	// MinReplicas and MaxReplicas bound the autoscaling: 1 <= Min <= Max.
	MinReplicas, MaxReplicas int32
	// QueueTarget is the autoscaling target per replica; zero means DefaultQueueTarget.
	QueueTarget int32
	// Aliases are extra public names of the instance.
	Aliases []string
}

// DefaultDeploymentName is the name of the ModelDeployment of a catalogue
// entry: the entry with its dots replaced by dashes.
func DefaultDeploymentName(entry string) string { return strings.ReplaceAll(entry, ".", "-") }

// BuildModelDeployment validates req against cat and returns the
// ModelDeployment to apply. A refusal is an *InvalidError.
func BuildModelDeployment(req DeployRequest, cat catalog.Catalog) (*v1alpha1.ModelDeployment, error) {
	ce, ok := cat.Get(req.Model)
	if !ok {
		return nil, invalidf("entrée inconnue du catalogue : %s", req.Model)
	}
	if ce.Gated {
		return nil, invalidf("modèle à accès restreint : non déployable")
	}
	var gpu v1alpha1.GPUSpec
	switch {
	case req.GPUFraction == "" && req.GPUCount == 0:
	case req.GPUFraction != "" && req.GPUCount != 0:
		return nil, invalidf("la fraction de GPU et le nombre de GPU sont exclusifs")
	case ce.Runtime != catalog.RuntimeVLLM:
		return nil, invalidf("la fraction et le nombre de GPU sont réservés aux modèles vLLM ; %s n'est pas servi par vLLM", ce.Name)
	case req.GPUFraction != "":
		if !ValidGPUFraction(req.GPUFraction) {
			return nil, invalidf("la fraction de GPU doit être strictement entre 0 et 1, avec deux décimales au plus (ex. 0.5) : %s", req.GPUFraction)
		}
		gpu = v1alpha1.GPUSpec{Fraction: req.GPUFraction}
	case req.GPUCount < 1:
		return nil, invalidf("le nombre de GPU doit valoir au moins 1")
	default:
		gpu = v1alpha1.GPUSpec{Count: req.GPUCount}
	}
	if req.Tenant != "" && req.Shared {
		return nil, invalidf("un locataire et une instance partagée sont exclusifs")
	}
	ns := SharedNamespace
	if req.Tenant != "" {
		ns = TenantNamespace(req.Tenant)
	}
	name := req.Name
	if name == "" {
		name = DefaultDeploymentName(req.Model)
	}
	if err := ValidDeploymentName(name); err != nil {
		return nil, &InvalidError{Msg: err.Error()}
	}
	queue := req.QueueTarget
	if queue == 0 {
		queue = DefaultQueueTarget
	}
	if req.MinReplicas < 1 || queue < 1 {
		return nil, invalidf("le nombre minimal de réplicas et la cible de file doivent valoir au moins 1")
	}
	if req.MaxReplicas < req.MinReplicas {
		return nil, invalidf("le nombre maximal de réplicas (%d) doit être supérieur ou égal au minimal (%d)", req.MaxReplicas, req.MinReplicas)
	}
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: v1alpha1.ModelDeploymentSpec{
			Model:       req.Model,
			Aliases:     req.Aliases,
			Autoscaling: v1alpha1.Autoscaling{MinReplicas: req.MinReplicas, MaxReplicas: req.MaxReplicas, QueueTarget: queue},
			GPU:         gpu,
		},
	}, nil
}

// ModelLister lists the ModelDeployments of all namespaces (*Client does).
type ModelLister interface {
	ListModelDeployments(ctx context.Context) ([]v1alpha1.ModelDeployment, error)
}

// ModelPruner is what PruneAllowedModels needs (*Client satisfies it).
type ModelPruner interface {
	ModelLister
	RemoveAllowedModels(ctx context.Context, tenant string, names ...string) ([]string, error)
}

// CheckNamesFree refuses md when one of its aliases (or, for a shared
// instance, its served name) is already declared by a ModelDeployment of
// another namespace: the operator gives a contested name to the oldest
// declarer, so a name must not move from one tenant to another. The refusal
// is a *NameTakenError.
func CheckNamesFree(ctx context.Context, c ModelLister, md *v1alpha1.ModelDeployment) error {
	names := slices.Clone(md.Spec.Aliases)
	if md.Namespace == SharedNamespace {
		names = append(names, ServedName(md))
	}
	mds, err := c.ListModelDeployments(ctx)
	if err != nil {
		return fmt.Errorf("lecture des modèles déployés : %w", err)
	}
	for _, n := range names {
		for i := range mds {
			other := &mds[i]
			if other.Namespace != md.Namespace && slices.Contains(DeclaredNames(other), n) {
				what := "alias"
				if n == ServedName(md) {
					what = "nom servi"
				}
				return &NameTakenError{Name: n, What: what, Namespace: other.Namespace, Object: other.Name}
			}
		}
	}
	return nil
}

// PruneResult is the outcome of PruneAllowedModels.
type PruneResult struct {
	// Owner is the tenant whose list was pruned; empty when md has none.
	Owner string
	// Removed are the names taken out of the allowedModels, sorted.
	Removed []string
	// Kept are the names that had to stay because they were the last
	// allowed models of the tenant, sorted.
	Kept []string
}

// PruneAllowedModels removes the names of the deleted md from the
// allowedModels of its owner tenant, except those another ModelDeployment of
// the same tenant still declares. A missing tenant has nothing to prune. The
// list is never emptied (every key inheriting it would be revoked): the names
// are then reported in Kept.
func PruneAllowedModels(ctx context.Context, c ModelPruner, md *v1alpha1.ModelDeployment) (PruneResult, error) {
	owner := OwnerTenant(md.Namespace)
	if owner == "" {
		return PruneResult{}, nil
	}
	mds, err := c.ListModelDeployments(ctx)
	if err != nil {
		return PruneResult{}, fmt.Errorf("lecture des modèles déployés : %w", err)
	}
	var names []string
	for _, n := range DeclaredNames(md) {
		still := false
		for i := range mds {
			other := &mds[i]
			if OwnerTenant(other.Namespace) == owner && slices.Contains(DeclaredNames(other), n) {
				still = true
				break
			}
		}
		if !still {
			names = append(names, n)
		}
	}
	removed, err := c.RemoveAllowedModels(ctx, owner, names...)
	switch {
	case apierrors.IsNotFound(err):
		return PruneResult{Owner: owner}, nil
	case errors.Is(err, ErrLastAllowedModels):
		slices.Sort(names)
		return PruneResult{Owner: owner, Kept: names}, nil
	case err != nil:
		return PruneResult{Owner: owner}, fmt.Errorf("mise à jour des modèles autorisés du locataire %s : %w", owner, err)
	}
	return PruneResult{Owner: owner, Removed: removed}, nil
}
