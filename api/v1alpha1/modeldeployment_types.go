// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Runtime is the inference engine serving a model.
// +kubebuilder:validation:Enum=vllm;llamacpp
type Runtime string

// Supported runtimes. An empty Runtime selects the profile default.
const (
	RuntimeVLLM     Runtime = "vllm"
	RuntimeLlamaCPP Runtime = "llamacpp"
)

// Autoscaling bounds the replicas of a model deployment.
// +kubebuilder:validation:XValidation:rule="!has(self.maxReplicas) || self.maxReplicas >= self.minReplicas",message="maxReplicas must be >= minReplicas"
type Autoscaling struct {
	// MinReplicas is the lower replica bound.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	MinReplicas int32 `json:"minReplicas,omitempty"`
	// MaxReplicas is the upper replica bound; unset means MinReplicas
	// (ApplyDefaults). It has no schema default: a default of 1 would reject
	// a spec setting only minReplicas above 1.
	// +kubebuilder:validation:Minimum=1
	MaxReplicas int32 `json:"maxReplicas,omitempty"`
	// QueueTarget is the autoscaling target per replica: for llama.cpp, the
	// requests waiting for a slot; for vLLM, the requests in flight (running
	// plus waiting).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=4
	QueueTarget int32 `json:"queueTarget,omitempty"`
}

// GPUSpec describes the GPU share of one replica (runtime vllm). Empty means
// one whole GPU. A fraction is a KAI Scheduler gpu-fraction: it needs KAI.
// +kubebuilder:validation:XValidation:rule="!(has(self.fraction) && has(self.count) && self.count > 0)",message="count and fraction are mutually exclusive"
type GPUSpec struct {
	// Count is the number of whole GPUs.
	// +kubebuilder:validation:Minimum=0
	Count int32 `json:"count,omitempty"`
	// Fraction is a fractional GPU request such as "0.5", strictly between 0 and 1.
	// +kubebuilder:validation:Pattern=`^0\.[0-9]{1,2}$`
	// +kubebuilder:validation:XValidation:rule="!self.matches('^0[.]0+$')",message="fraction must be greater than 0"
	Fraction string `json:"fraction,omitempty"`
}

// ModelDeploymentSpec is the desired state of a ModelDeployment.
type ModelDeploymentSpec struct {
	// Model is the catalogue model identifier. It never contains "/": the
	// model of a dedicated instance is served as "<tenant>/<model>".
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._-]*$`
	Model string `json:"model"`
	// Runtime selects the inference engine; empty = profile default.
	Runtime Runtime `json:"runtime,omitempty"`
	// Autoscaling bounds the replicas.
	Autoscaling Autoscaling `json:"autoscaling,omitempty"`
	// Quantization is the quantization scheme, for example "awq".
	Quantization string `json:"quantization,omitempty"`
	// GPU is the GPU request of each replica.
	GPU GPUSpec `json:"gpu,omitempty"`
	// Aliases are the public model names routed to this deployment. They
	// never contain "/", which is reserved for the tenant-scoped model names
	// of dedicated instances ("<tenant>/<model>").
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:XValidation:rule="self.all(a, self.filter(b, b == a).size() == 1)",message="aliases must be unique"
	// +kubebuilder:validation:XValidation:rule="self.all(a, !a.contains('/'))",message="aliases must not contain '/'"
	Aliases []string `json:"aliases,omitempty"`
}

// ModelDeploymentStatus is the observed state of a ModelDeployment.
type ModelDeploymentStatus struct {
	// Phase is a coarse lifecycle phase.
	Phase string `json:"phase,omitempty"`
	// Endpoint is the in-cluster URL serving the model.
	Endpoint string `json:"endpoint,omitempty"`
	// ReadyReplicas is the number of ready replicas.
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`
	// Conditions report the reconciliation state.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=`.spec.model`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Ready replicas",type=integer,JSONPath=`.status.readyReplicas`

// ModelDeployment serves one model through an inference runtime.
type ModelDeployment struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelDeploymentSpec   `json:"spec,omitempty"`
	Status ModelDeploymentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ModelDeploymentList is a list of ModelDeployment.
type ModelDeploymentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelDeployment `json:"items"`
}

// ApplyDefaults fills the autoscaling defaults the CRD schema also declares,
// for objects built in code rather than read from the API server.
func ApplyDefaults(md *ModelDeployment) {
	a := &md.Spec.Autoscaling
	if a.MinReplicas == 0 {
		a.MinReplicas = 1
	}
	if a.MaxReplicas == 0 {
		a.MaxReplicas = a.MinReplicas
	}
	if a.QueueTarget == 0 {
		a.QueueTarget = 4
	}
}

func init() {
	register(&ModelDeployment{}, &ModelDeploymentList{})
}
