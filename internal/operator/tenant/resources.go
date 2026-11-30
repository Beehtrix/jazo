// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package tenant

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	networkingv1ac "k8s.io/client-go/applyconfigurations/networking/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/operator/common"
)

// APIKeysAccess is the name of the Role and RoleBinding that let jazo-api read
// the Secret of an API key it has just created, in each tenant namespace.
const APIKeysAccess = "jazo-api-keys"

const (
	// labelPodSecurity is the Pod Security admission level of the tenant namespace.
	labelPodSecurity = "pod-security.kubernetes.io/enforce"
	podSecurityLevel = "baseline"
	// labelNamespaceName is set by the API server on every namespace.
	labelNamespaceName = "kubernetes.io/metadata.name"

	// GPUQuotaName is the ResourceQuota holding the GPU quota of the tenant namespace.
	GPUQuotaName = "jazo-gpu"
	// gpuResource is the quota key of the NVIDIA GPU requests.
	gpuResource corev1.ResourceName = "requests.nvidia.com/gpu"

	// DefaultDenyPolicy is the NetworkPolicy denying all traffic of the tenant namespace.
	DefaultDenyPolicy = "default-deny"
	// AllowPlatformPolicy is the NetworkPolicy allowing DNS, the gateway and monitoring.
	AllowPlatformPolicy = "allow-platform"

	// parentQueue is the KAI queue every tenant queue hangs from.
	parentQueue = "jazo"
	// gatewayPort is the LiteLLM proxy port in the jazo-gateway namespace.
	gatewayPort = 4000
)

// GroupPath returns the Keycloak group of tenant name.
func GroupPath(name string) string { return "tenants/" + name }

// AdminGroupPath returns the Keycloak group of the administrators of tenant name.
func AdminGroupPath(name string) string { return GroupPath(name) + "/" + name + ".admins" }

// ViewerGroupPath returns the Keycloak group of the viewers of tenant name.
func ViewerGroupPath(name string) string { return GroupPath(name) + "/" + name + ".viewers" }

// displayName returns the display name of tn, its name when unset.
func displayName(tn *v1alpha1.Tenant) string {
	if tn.Spec.DisplayName != "" {
		return tn.Spec.DisplayName
	}
	return tn.Name
}

func labels(tn *v1alpha1.Tenant) map[string]string {
	return map[string]string{common.LabelTenant: tn.Name}
}

// ownerRef is the controller reference of tn. A cluster-scoped owner is valid
// for both cluster-scoped and namespaced dependents.
func ownerRef(tn *v1alpha1.Tenant) *metav1ac.OwnerReferenceApplyConfiguration {
	return metav1ac.OwnerReference().
		WithAPIVersion(v1alpha1.GroupVersion.String()).
		WithKind("Tenant").
		WithName(tn.Name).
		WithUID(tn.UID).
		WithController(true)
}

func namespace(tn *v1alpha1.Tenant) *corev1ac.NamespaceApplyConfiguration {
	l := labels(tn)
	l[labelPodSecurity] = podSecurityLevel
	return corev1ac.Namespace(common.TenantNamespace(tn.Name)).
		WithLabels(l).
		WithOwnerReferences(ownerRef(tn))
}

func gpuQuota(tn *v1alpha1.Tenant) *corev1ac.ResourceQuotaApplyConfiguration {
	return corev1ac.ResourceQuota(GPUQuotaName, common.TenantNamespace(tn.Name)).
		WithLabels(labels(tn)).
		WithOwnerReferences(ownerRef(tn)).
		WithSpec(corev1ac.ResourceQuotaSpec().
			WithHard(corev1.ResourceList{gpuResource: tn.Spec.GPUQuota}))
}

// namespacePeer selects the namespace called name.
func namespacePeer(name string) *networkingv1ac.NetworkPolicyPeerApplyConfiguration {
	return networkingv1ac.NetworkPolicyPeer().
		WithNamespaceSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{labelNamespaceName: name}))
}

func port(proto corev1.Protocol, p int) *networkingv1ac.NetworkPolicyPortApplyConfiguration {
	return networkingv1ac.NetworkPolicyPort().WithProtocol(proto).WithPort(intstr.FromInt32(int32(p)))
}

// networkPolicies denies all traffic of the tenant namespace, then allows DNS,
// the LiteLLM gateway, and ingress from the gateway and the monitoring stack.
func networkPolicies(tn *v1alpha1.Tenant) []*networkingv1ac.NetworkPolicyApplyConfiguration {
	ns := common.TenantNamespace(tn.Name)
	both := []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}
	deny := networkingv1ac.NetworkPolicy(DefaultDenyPolicy, ns).
		WithLabels(labels(tn)).
		WithOwnerReferences(ownerRef(tn)).
		WithSpec(networkingv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector()).
			WithPolicyTypes(both...))
	allow := networkingv1ac.NetworkPolicy(AllowPlatformPolicy, ns).
		WithLabels(labels(tn)).
		WithOwnerReferences(ownerRef(tn)).
		WithSpec(networkingv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector()).
			WithPolicyTypes(both...).
			WithEgress(
				networkingv1ac.NetworkPolicyEgressRule().
					WithTo(namespacePeer("kube-system")).
					WithPorts(port(corev1.ProtocolUDP, 53), port(corev1.ProtocolTCP, 53)),
				networkingv1ac.NetworkPolicyEgressRule().
					WithTo(namespacePeer("jazo-gateway")).
					WithPorts(port(corev1.ProtocolTCP, gatewayPort)),
			).
			WithIngress(networkingv1ac.NetworkPolicyIngressRule().
				WithFrom(namespacePeer("jazo-gateway"), namespacePeer("jazo-monitoring"))))
	return []*networkingv1ac.NetworkPolicyApplyConfiguration{deny, allow}
}

// queue is the KAI Queue of tn: the GPU quota of the tenant under the jazo
// parent queue, CPU and memory unlimited. Queues are cluster-scoped and share
// their names with the platform queues (jazo, default-queue…): it is named like
// the namespace of the tenant, tenant-<name>, so that no tenant name can
// collide with them. The operator labels the pods of the tenant with it.
func queue(tn *v1alpha1.Tenant) *unstructured.Unstructured {
	unlimited := func() map[string]any {
		return map[string]any{"quota": int64(-1), "overQuotaWeight": int64(1), "limit": int64(-1)}
	}
	q := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": common.TenantNamespace(tn.Name)},
		"spec": map[string]any{
			"displayName": displayName(tn),
			"parentQueue": parentQueue,
			"resources": map[string]any{
				"gpu":    map[string]any{"quota": tn.Spec.GPUQuota.AsApproximateFloat64(), "overQuotaWeight": int64(1), "limit": int64(-1)},
				"cpu":    unlimited(),
				"memory": unlimited(),
			},
		},
	}}
	q.SetGroupVersionKind(QueueGVK)
	q.SetLabels(labels(tn))
	ctrl := true
	q.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: v1alpha1.GroupVersion.String(), Kind: "Tenant", Name: tn.Name, UID: tn.UID,
		Controller: &ctrl,
	}})
	return q
}

// apiKeysRole is the Role APIKeysAccess: `get` on Secrets, nothing else (no
// list, no watch, no other resource). The API reads one Secret by name, the
// one of the key it has just created.
func apiKeysRole(tn *v1alpha1.Tenant) *rbacv1ac.RoleApplyConfiguration {
	return rbacv1ac.Role(APIKeysAccess, common.TenantNamespace(tn.Name)).
		WithLabels(labels(tn)).
		WithOwnerReferences(ownerRef(tn)).
		WithRules(rbacv1ac.PolicyRule().
			WithAPIGroups("").
			WithResources("secrets").
			WithVerbs("get"))
}

// apiKeysRoleBinding binds apiKeysRole to the single ServiceAccount sa.
func apiKeysRoleBinding(tn *v1alpha1.Tenant, sa ServiceAccountRef) *rbacv1ac.RoleBindingApplyConfiguration {
	return rbacv1ac.RoleBinding(APIKeysAccess, common.TenantNamespace(tn.Name)).
		WithLabels(labels(tn)).
		WithOwnerReferences(ownerRef(tn)).
		WithRoleRef(rbacv1ac.RoleRef().
			WithAPIGroup(rbacv1.GroupName).
			WithKind("Role").
			WithName(APIKeysAccess)).
		WithSubjects(rbacv1ac.Subject().
			WithKind(rbacv1.ServiceAccountKind).
			WithName(sa.Name).
			WithNamespace(sa.Namespace))
}

// ServiceAccountRef names a ServiceAccount.
type ServiceAccountRef struct{ Namespace, Name string }

// ParseServiceAccount parses the flag --api-service-account: "<namespace>/<name>"
// with a DNS label namespace and a DNS subdomain name, or "" (nil, no error:
// the access is not granted).
func ParseServiceAccount(v string) (*ServiceAccountRef, error) {
	if v == "" {
		return nil, nil
	}
	ns, name, ok := strings.Cut(v, "/")
	if !ok || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, fmt.Errorf("--api-service-account %q: want <namespace>/<name> (a DNS label and a DNS name)", v)
	}
	return &ServiceAccountRef{Namespace: ns, Name: name}, nil
}
