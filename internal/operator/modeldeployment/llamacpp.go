// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	networkingv1ac "k8s.io/client-go/applyconfigurations/networking/v1"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
)

// The llama.cpp workload reproduces the J1 static model
// (platform-core/models/local/llamacpp-qwen2-5-0-5b.yaml until J2a) for any catalogue entry.

const (
	// LabelModel marks every object rendered for a ModelDeployment with its name.
	LabelModel    = "jazo.ai/model"
	labelName     = "app.kubernetes.io/name"
	labelInstance = "app.kubernetes.io/instance"
	llamaCppName  = "llamacpp"
	// llamaServerContainer is the name of the llama.cpp server container.
	llamaServerContainer = "llama-server"

	// DefaultLlamaCppImage is the llama.cpp server image pinned in platform-core/VERSIONS.md.
	DefaultLlamaCppImage = "ghcr.io/ggml-org/llama.cpp:server-b12182"
	// DefaultCurlImage is the download init container image pinned in platform-core/VERSIONS.md.
	DefaultCurlImage = "curlimages/curl:8.23.0"

	// Port is the HTTP port of llama-server and of the Service.
	Port        = 8080
	portName    = "http"
	contextSize = "4096"
	// embedContextSize is the context of bge-m3 (8 192 tokens); an encoder
	// keeps no KV cache, so it costs no memory.
	embedContextSize = "8192"
	// embedBatchSize bounds the tokens of one embedding input.
	embedBatchSize = "2048"
	modelDir       = "/models"
	cacheVolume    = "model-cache"
	// envAllowInternet carries the cluster variable JAZO_ALLOW_INTERNET to the init container.
	envAllowInternet = "JAZO_ALLOW_INTERNET"
)

// FetchScript is the init container script: it keeps a cached model whose
// checksum is valid, downloads it only when JAZO_ALLOW_INTERNET is "true", and
// discards a download whose checksum does not match. The offline refusal is
// French: `jazo install` shows it to the user through the termination message.
const FetchScript = `# A cached model with a valid checksum is used as is, offline.
if [ -f "$MODEL_FILE" ] && echo "$MODEL_SHA256  $MODEL_FILE" | sha256sum -c -; then
  exit 0
fi
# The operator sets JAZO_ALLOW_INTERNET from the cluster variable of the same name.
if [ "${JAZO_ALLOW_INTERNET}" != "true" ]; then
  echo "allowInternet est désactivé et aucun miroir n'est configuré : impossible de télécharger le modèle" >&2
  exit 1
fi
curl -fsSL --retry 5 -o "$MODEL_FILE.part" "$MODEL_URL"
if ! echo "$MODEL_SHA256  $MODEL_FILE.part" | sha256sum -c -; then
  rm -f "$MODEL_FILE.part"
  exit 1
fi
mv "$MODEL_FILE.part" "$MODEL_FILE"
`

// Images are the container images of the model workloads.
type Images struct {
	// LlamaCpp is the llama.cpp server image; empty means DefaultLlamaCppImage.
	LlamaCpp string
	// Curl is the image of the download init container; empty means DefaultCurlImage.
	Curl string
	// VLLM is the vLLM server image; empty means DefaultVLLMImage.
	VLLM string
}

func (i Images) withDefaults() Images {
	if i.LlamaCpp == "" {
		i.LlamaCpp = DefaultLlamaCppImage
	}
	if i.Curl == "" {
		i.Curl = DefaultCurlImage
	}
	if i.VLLM == "" {
		i.VLLM = DefaultVLLMImage
	}
	return i
}

// workload is what the objects of one ModelDeployment are rendered from.
type workload struct {
	// md has its defaults applied (v1alpha1.ApplyDefaults).
	md    *v1alpha1.ModelDeployment
	entry catalog.Entry
	// runtime is the effective runtime (effectiveRuntime).
	runtime       v1alpha1.Runtime
	images        Images
	allowInternet bool
	// kai places the vLLM pods with the KAI Scheduler, in queue.
	kai   bool
	queue string
}

// CacheName is the name of the model cache PVC of ModelDeployment name.
func CacheName(name string) string { return name + "-model-cache" }

// ServerPort is the HTTP port of the server of runtime rt and of its Service.
func ServerPort(rt v1alpha1.Runtime) int32 {
	if rt == v1alpha1.RuntimeVLLM {
		return VLLMPort
	}
	return Port
}

// Endpoint is the in-cluster URL of the server of md, running runtime rt.
func Endpoint(md *v1alpha1.ModelDeployment, rt v1alpha1.Runtime) string {
	return fmt.Sprintf("http://%s.%s.svc:%d", md.Name, md.Namespace, ServerPort(rt))
}

// selectorLabels select the pods of md; they are immutable once the Deployment exists.
func selectorLabels(md *v1alpha1.ModelDeployment) map[string]string {
	return map[string]string{labelName: llamaCppName, labelInstance: md.Name}
}

// labels are the labels of every object rendered for md.
func labels(md *v1alpha1.ModelDeployment) map[string]string {
	l := selectorLabels(md)
	l[LabelModel] = md.Name
	return l
}

// ownerRef is the controller reference of md, owner of every rendered object.
func ownerRef(md *v1alpha1.ModelDeployment) *metav1ac.OwnerReferenceApplyConfiguration {
	return metav1ac.OwnerReference().
		WithAPIVersion(v1alpha1.GroupVersion.String()).
		WithKind("ModelDeployment").
		WithName(md.Name).
		WithUID(md.UID).
		WithController(true)
}

func (w workload) modelPath() string { return modelDir + "/" + w.entry.File }

func (w workload) cache() *corev1ac.PersistentVolumeClaimApplyConfiguration {
	size := resource.MustParse(strconv.Itoa(w.entry.CacheSizeGiB) + "Gi")
	return corev1ac.PersistentVolumeClaim(CacheName(w.md.Name), w.md.Namespace).
		WithLabels(labels(w.md)).
		WithOwnerReferences(ownerRef(w.md)).
		WithSpec(corev1ac.PersistentVolumeClaimSpec().
			WithAccessModes(corev1.ReadWriteOnce).
			WithResources(corev1ac.VolumeResourceRequirements().
				WithRequests(corev1.ResourceList{corev1.ResourceStorage: size})))
}

// deployment renders the llama.cpp Deployment. The replica count is left to
// the ScaledObject (KEDA): the operator does not set it.
func (w workload) deployment() *appsv1ac.DeploymentApplyConfiguration {
	md := w.md
	return appsv1ac.Deployment(md.Name, md.Namespace).
		WithLabels(labels(md)).
		WithOwnerReferences(ownerRef(md)).
		WithSpec(appsv1ac.DeploymentSpec().
			// The model cache is a ReadWriteOnce volume: never run two
			// generations of pods at once.
			WithStrategy(appsv1ac.DeploymentStrategy().WithType(appsv1.RecreateDeploymentStrategyType)).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(selectorLabels(md))).
			WithTemplate(corev1ac.PodTemplateSpec().
				WithLabels(labels(md)).
				WithSpec(corev1ac.PodSpec().
					WithSecurityContext(corev1ac.PodSecurityContext().
						WithFSGroup(CacheFSGroup).
						WithFSGroupChangePolicy(corev1.FSGroupChangeOnRootMismatch)).
					WithInitContainers(w.fetchContainer()).
					WithContainers(w.serverContainer()).
					WithVolumes(corev1ac.Volume().
						WithName(cacheVolume).
						WithPersistentVolumeClaim(corev1ac.PersistentVolumeClaimVolumeSource().
							WithClaimName(CacheName(md.Name)))))))
}

// fetchContainer downloads and verifies the model file (FetchScript).
func (w workload) fetchContainer() *corev1ac.ContainerApplyConfiguration {
	allow := "false"
	if w.allowInternet {
		allow = "true"
	}
	return corev1ac.Container().
		WithName("fetch-model").
		WithImage(w.images.Curl).
		// Surfaces the last log lines (e.g. the offline refusal) in
		// lastState.terminated.message, where `jazo install` and the
		// operator read them.
		WithTerminationMessagePolicy(corev1.TerminationMessageFallbackToLogsOnError).
		WithEnv(
			corev1ac.EnvVar().WithName("MODEL_URL").WithValue(w.entry.URL),
			corev1ac.EnvVar().WithName("MODEL_SHA256").WithValue(w.entry.SHA256),
			corev1ac.EnvVar().WithName("MODEL_FILE").WithValue(w.modelPath()),
			corev1ac.EnvVar().WithName(envAllowInternet).WithValue(allow),
		).
		WithCommand("/bin/sh", "-ec", FetchScript).
		WithVolumeMounts(corev1ac.VolumeMount().WithName(cacheVolume).WithMountPath(modelDir))
}

// serverArgs are the llama-server arguments. A chat model gets its context
// size; an embedding model (catalog.TaskEmbed) serves /v1/embeddings only
// (--embeddings) with a physical batch as large as its longest input:
// llama.cpp embeds an input in one batch and refuses a longer one. The
// pooling is read from the GGUF metadata (bge-m3: bert.pooling_type 2, CLS,
// as its model card prescribes), so no --pooling flag. No chat template flag
// is ever set.
func (w workload) serverArgs() []string {
	args := []string{
		"-m", w.modelPath(),
		"--host", "0.0.0.0",
		"--port", strconv.Itoa(Port),
	}
	if w.entry.Task == catalog.TaskEmbed {
		args = append(args,
			"-c", embedContextSize,
			"-b", embedBatchSize,
			"-ub", embedBatchSize,
			"--embeddings",
		)
	} else {
		args = append(args, "-c", contextSize)
	}
	return append(args, "--alias", w.md.Spec.Model, "--metrics")
}

// memory returns the memory request and limit of llama-server. The requests
// come from measurement on the local profile (10 Nov 2026, + ~25 %): the
// chat model qwen2.5-0.5b-instruct uses 314 MiB at rest and 505 MiB with
// four concurrent completions, the embedding model bge-m3 455 MiB at rest
// and 529 MiB under load. The limits leave room for peaks: bge-m3 Q8_0
// peaked at about 1.1 GiB with four inputs of 2 048 tokens (b12182, see
// docs/architecture.md §7). llama.cpp only serves the small CPU entries of
// the catalog; a larger CPU entry needs a request of its own (catalog).
func (w workload) memory() (request, limit resource.Quantity) {
	if w.entry.Task == catalog.TaskEmbed {
		return resource.MustParse("640Mi"), resource.MustParse("1536Mi")
	}
	return resource.MustParse("640Mi"), resource.MustParse("2Gi")
}

// serverContainer runs llama-server on the cached model, with its Prometheus metrics.
func (w workload) serverContainer() *corev1ac.ContainerApplyConfiguration {
	memRequest, memLimit := w.memory()
	return corev1ac.Container().
		WithName(llamaServerContainer).
		WithImage(w.images.LlamaCpp).
		WithArgs(w.serverArgs()...).
		WithPorts(corev1ac.ContainerPort().WithName(portName).WithContainerPort(Port).WithProtocol(corev1.ProtocolTCP)).
		WithReadinessProbe(corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/health").WithPort(intstr.FromString(portName))).
			WithPeriodSeconds(10).
			WithFailureThreshold(3)).
		// Local profile sizing (J1): the whole stack schedules on a 2-vCPU
		// host (100m since J2d: chat, embeddings, a tenant model and the chat UI
		// must fit on a 2-vCPU CI runner); no CPU limit, llama.cpp takes what
		// is idle, so the request only budgets scheduling.
		WithResources(corev1ac.ResourceRequirements().
			WithRequests(corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: memRequest,
			}).
			WithLimits(corev1.ResourceList{corev1.ResourceMemory: memLimit})).
		WithVolumeMounts(corev1ac.VolumeMount().WithName(cacheVolume).WithMountPath(modelDir).WithReadOnly(true))
}

func (w workload) service() *corev1ac.ServiceApplyConfiguration {
	return corev1ac.Service(w.md.Name, w.md.Namespace).
		WithLabels(labels(w.md)).
		WithOwnerReferences(ownerRef(w.md)).
		WithSpec(corev1ac.ServiceSpec().
			WithSelector(selectorLabels(w.md)).
			WithPorts(corev1ac.ServicePort().
				WithName(portName).
				WithPort(ServerPort(w.runtime)).
				WithTargetPort(intstr.FromString(portName)).
				WithProtocol(corev1.ProtocolTCP)))
}

// CacheFSGroup is the fsGroup of the model pods: the model cache volume is
// group-owned and group-writable by it, so the non-root download init
// container (curlimages/curl, uid 100) can write to a root-owned block
// volume (Scaleway CSI). 101 is the primary group of that image.
const CacheFSGroup int64 = 101

// DownloadPolicyName is the name of the NetworkPolicy letting the pods of
// ModelDeployment name download their weights.
func DownloadPolicyName(name string) string { return name + "-download" }

// downloadPolicy renders the NetworkPolicy allowing the pods of the model
// DNS (kube-system, 53) and HTTPS/HTTP egress, rendered only when the cluster
// allows the Internet: tenant namespaces deny egress by default
// (default-deny, allow-platform) and the fetch-model init container downloads
// the weights from the catalogue URL. The DNS rule is needed because the
// policy itself isolates the pod's egress: in a namespace without another
// policy (jazo-models), it would otherwise block name resolution.
func (w workload) downloadPolicy() *networkingv1ac.NetworkPolicyApplyConfiguration {
	md := w.md
	portProto := func(proto corev1.Protocol, p int) *networkingv1ac.NetworkPolicyPortApplyConfiguration {
		return networkingv1ac.NetworkPolicyPort().WithProtocol(proto).WithPort(intstr.FromInt(p))
	}
	port := func(p int) *networkingv1ac.NetworkPolicyPortApplyConfiguration {
		return portProto(corev1.ProtocolTCP, p)
	}
	kubeSystem := networkingv1ac.NetworkPolicyPeer().WithNamespaceSelector(
		metav1ac.LabelSelector().WithMatchLabels(map[string]string{"kubernetes.io/metadata.name": "kube-system"}))
	return networkingv1ac.NetworkPolicy(DownloadPolicyName(md.Name), md.Namespace).
		WithLabels(labels(md)).
		WithOwnerReferences(ownerRef(md)).
		WithSpec(networkingv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{LabelModel: md.Name})).
			WithPolicyTypes(networkingv1.PolicyTypeEgress).
			WithEgress(
				networkingv1ac.NetworkPolicyEgressRule().
					WithTo(kubeSystem).
					WithPorts(portProto(corev1.ProtocolUDP, 53), portProto(corev1.ProtocolTCP, 53)),
				networkingv1ac.NetworkPolicyEgressRule().
					WithTo(networkingv1ac.NetworkPolicyPeer().WithIPBlock(networkingv1ac.IPBlock().WithCIDR("0.0.0.0/0"))).
					WithPorts(port(443), port(80))))
}
