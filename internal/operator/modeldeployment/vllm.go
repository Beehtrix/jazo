// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"

	"jazo.ai/platform/internal/catalog"
)

// The vLLM workload serves a catalogue entry packaged for runtime vllm from
// the Hugging Face weights at its pinned revision, on a GPU node. Arguments,
// health endpoint, metric and image entrypoint (`vllm serve`) were checked at
// vLLM v0.32.0; the KAI names at KAI Scheduler v0.18.7 (task 2 report of J2c).

const (
	// DefaultVLLMImage is the vLLM OpenAI-compatible server image pinned in platform-core/VERSIONS.md.
	DefaultVLLMImage = "vllm/vllm-openai:v0.32.0"
	// VLLMPort is the HTTP port of the vLLM server and of its Service.
	VLLMPort = 8000
	// vllmContainer is the name of the vLLM server container.
	vllmContainer = "vllm"

	// KAISchedulerName is the scheduler of the KAI Scheduler.
	KAISchedulerName = "kai-scheduler"
	// LabelKAIQueue is the pod label naming the KAI queue: the queue of the
	// owning tenant, named like its namespace (tenant-<name>).
	LabelKAIQueue = "kai.scheduler/queue"
	// AnnotationGPUFraction is the KAI pod annotation requesting a GPU fraction;
	// such a pod must not also request nvidia.com/gpu.
	AnnotationGPUFraction = "gpu-fraction"
	// KAIPriorityClass is the PriorityClass of the vLLM pods: a JAZO-owned class
	// (value 75, platform-core/infrastructure/configs/cloud-kai) below 100, the
	// value from which KAI Scheduler treats a pod as non-preemptible. The chart
	// class "inference" (125) is non-preemptible: such a pod cannot go over the
	// quota of its queue nor be reclaimed, and a queue with quota 0 never
	// schedules it. test/policy checks that the class exists with a value < 100.
	KAIPriorityClass = "jazo-inference"

	hfCacheVolume = "hf-cache"
	// hfHome is HF_HOME in the vLLM container: the Hugging Face cache, on the PVC.
	hfHome    = "/hf-cache"
	shmVolume = "dshm"
	// shmSize bounds /dev/shm, used by the PyTorch inter-process buffers.
	shmSize = "2Gi"
	// startupTimeoutSeconds is how long the startup probe waits for the first
	// /health answer: download of the weights and load on the GPU.
	startupTimeoutSeconds = 30 * 60
	probePeriodSeconds    = 10
	// probeTimeoutSeconds bounds a /health answer: the default 1 s is short for
	// a server busy with a batch.
	probeTimeoutSeconds = 5
)

// HFCacheName is the name of the Hugging Face cache PVC of ModelDeployment name.
func HFCacheName(name string) string { return name + "-hf-cache" }

// hfCache is the PVC holding the Hugging Face cache of the vLLM server.
func (w workload) hfCache() *corev1ac.PersistentVolumeClaimApplyConfiguration {
	size := resource.MustParse(strconv.Itoa(w.entry.CacheSizeGiB) + "Gi")
	return corev1ac.PersistentVolumeClaim(HFCacheName(w.md.Name), w.md.Namespace).
		WithLabels(labels(w.md)).
		WithOwnerReferences(ownerRef(w.md)).
		WithSpec(corev1ac.PersistentVolumeClaimSpec().
			WithAccessModes(corev1.ReadWriteOnce).
			WithResources(corev1ac.VolumeResourceRequirements().
				WithRequests(corev1.ResourceList{corev1.ResourceStorage: size})))
}

// vllmArgs are the arguments of `vllm serve` (the image entrypoint). The
// server answers to the ModelDeployment name only (--served-model-name):
// LiteLLM sends it as the upstream model of every served name. A Mistral
// format entry makes vLLM read the tokenizer, the configuration and the
// weights in that format; a reasoning model gets its parser, which moves the
// reasoning out of the answer (reasoning_content); an entry that bounds the
// parallel sequences gets --max-num-seqs. Qwen3.8 needs it: vLLM v0.32.0
// reserves one state block per sequence at start and refuses its own default
// of 1 024 ("max_num_seqs (1024) exceeds available Mamba cache blocks (325)",
// seen on an H100 of the lab, 14 November 2026).
//
// --ignore-patterns keeps the copy of the weights that some repositories carry
// under original/ out of the cache volume. vLLM's own default (original/**/*)
// misses the files directly in that directory, and with a pinned revision
// vLLM v0.32.0 does not narrow the download to the files of the safetensors
// index: openai/gpt-oss-20b then downloads its 13.8 GB twice and fills the
// volume (seen on the lab, 14 November 2026).
func (w workload) vllmArgs() []string {
	args := []string{
		"--model", w.entry.Repo,
		"--revision", w.entry.Revision,
		"--served-model-name", w.md.Name,
		"--max-model-len", strconv.Itoa(w.entry.ContextLength),
		"--gpu-memory-utilization", memoryUtilization(w.md.Spec.GPU),
		"--ignore-patterns", "original/*",
		"--port", strconv.Itoa(VLLMPort),
	}
	if w.entry.Quantization != "" {
		args = append(args, "--quantization", w.entry.Quantization)
	}
	if w.entry.Format == catalog.FormatMistral {
		args = append(args, "--tokenizer-mode", "mistral", "--config-format", "mistral", "--load-format", "mistral")
	}
	if w.entry.ReasoningParser != "" {
		args = append(args, "--reasoning-parser", w.entry.ReasoningParser)
	}
	if w.entry.MaxNumSeqs > 0 {
		args = append(args, "--max-num-seqs", strconv.Itoa(w.entry.MaxNumSeqs))
	}
	return args
}

// vllmDeployment renders the vLLM Deployment: same name and selector as the
// llama.cpp one (the selector is immutable, a runtime change applies over
// it), GPU node placement, KAI scheduling when installed. The replica count
// is left to KEDA.
func (w workload) vllmDeployment() *appsv1ac.DeploymentApplyConfiguration {
	md := w.md
	podLabels := labels(md)
	pod := corev1ac.PodSpec().
		WithNodeSelector(map[string]string{LabelGPUPresent: "true"}).
		WithTolerations(corev1ac.Toleration().
			WithKey(string(ResourceGPU)).
			WithOperator(corev1.TolerationOpExists).
			WithEffect(corev1.TaintEffectNoSchedule)).
		WithContainers(w.vllmContainer()).
		WithVolumes(
			corev1ac.Volume().WithName(hfCacheVolume).
				WithPersistentVolumeClaim(corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(HFCacheName(md.Name))),
			corev1ac.Volume().WithName(shmVolume).
				WithEmptyDir(corev1ac.EmptyDirVolumeSource().
					WithMedium(corev1.StorageMediumMemory).
					WithSizeLimit(resource.MustParse(shmSize))),
		)
	if w.kai {
		podLabels[LabelKAIQueue] = w.queue
		pod = pod.WithSchedulerName(KAISchedulerName).WithPriorityClassName(KAIPriorityClass)
	}
	tpl := corev1ac.PodTemplateSpec().WithLabels(podLabels).WithSpec(pod)
	if f := md.Spec.GPU.Fraction; f != "" {
		tpl = tpl.WithAnnotations(map[string]string{AnnotationGPUFraction: f})
	}
	return appsv1ac.Deployment(md.Name, md.Namespace).
		WithLabels(labels(md)).
		WithOwnerReferences(ownerRef(md)).
		WithSpec(appsv1ac.DeploymentSpec().
			// The cache is a ReadWriteOnce volume, and a GPU share is not
			// freed before the old pod stops: never two generations at once.
			WithStrategy(appsv1ac.DeploymentStrategy().WithType(appsv1.RecreateDeploymentStrategyType)).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(selectorLabels(md))).
			WithTemplate(tpl))
}

// gpuCount is the number of whole GPUs of a replica; an empty spec.gpu is one GPU.
func (w workload) gpuCount() int64 {
	if w.md.Spec.GPU.Count > 0 {
		return int64(w.md.Spec.GPU.Count)
	}
	return 1
}

// vllmContainer runs `vllm serve` on the pinned weights. A fractional replica
// is placed by its KAI annotation and requests no nvidia.com/gpu.
func (w workload) vllmContainer() *corev1ac.ContainerApplyConfiguration {
	probe := func() *corev1ac.ProbeApplyConfiguration {
		return corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath("/health").WithPort(intstr.FromString(portName))).
			WithPeriodSeconds(probePeriodSeconds).
			WithTimeoutSeconds(probeTimeoutSeconds)
	}
	c := corev1ac.Container().
		WithName(vllmContainer).
		WithImage(w.images.VLLM).
		WithArgs(w.vllmArgs()...).
		WithEnv(corev1ac.EnvVar().WithName("HF_HOME").WithValue(hfHome)).
		WithPorts(corev1ac.ContainerPort().WithName(portName).WithContainerPort(VLLMPort).WithProtocol(corev1.ProtocolTCP)).
		WithStartupProbe(probe().WithFailureThreshold(startupTimeoutSeconds/probePeriodSeconds)).
		WithReadinessProbe(probe().WithFailureThreshold(3)).
		// The last log lines (CUDA out of memory, bad revision…) reach
		// lastState.terminated.message, read by the operator (RuntimeCrash).
		WithTerminationMessagePolicy(corev1.TerminationMessageFallbackToLogsOnError).
		WithVolumeMounts(
			corev1ac.VolumeMount().WithName(hfCacheVolume).WithMountPath(hfHome),
			corev1ac.VolumeMount().WithName(shmVolume).WithMountPath("/dev/shm"),
		)
	if w.md.Spec.GPU.Fraction == "" {
		c = c.WithResources(corev1ac.ResourceRequirements().
			WithLimits(corev1.ResourceList{ResourceGPU: *resource.NewQuantity(w.gpuCount(), resource.DecimalSI)}))
	}
	return c
}
