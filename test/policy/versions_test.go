// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package policy holds static checks over the embedded platform-core manifests.
package policy

import (
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	platform "jazo.ai/platform"
	"jazo.ai/platform/internal/operator/modeldeployment"
)

var (
	exactVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)
	substitution = regexp.MustCompile(`^\$\{[A-Z0-9_]+\}$`)
)

// manifestDoc is one decoded YAML document and the embedded file it came from.
type manifestDoc struct {
	file string
	obj  map[string]any
}

// loadDocs decodes every YAML document embedded under platform-core.
func loadDocs(t *testing.T) []manifestDoc {
	t.Helper()
	var docs []manifestDoc
	err := fs.WalkDir(platform.PlatformCore, "platform-core", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || p == "platform-core/.keep" {
			return nil
		}
		if ext := path.Ext(p); ext != ".yaml" && ext != ".yml" {
			return nil
		}
		data, err := fs.ReadFile(platform.PlatformCore, p)
		if err != nil {
			return err
		}
		for i, raw := range strings.Split("\n"+string(data), "\n---") {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			var obj map[string]any
			if err := yaml.Unmarshal([]byte(raw), &obj); err != nil {
				t.Fatalf("%s: document %d: %v", p, i, err)
			}
			if obj != nil {
				docs = append(docs, manifestDoc{file: p, obj: obj})
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk platform-core: %v", err)
	}
	return docs
}

// helmReleases returns the HelmRelease documents and fails if there are none.
func helmReleases(t *testing.T, docs []manifestDoc) []manifestDoc {
	t.Helper()
	var out []manifestDoc
	for _, d := range docs {
		if d.obj["kind"] == "HelmRelease" {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		t.Fatal("platform-core contains no HelmRelease: embed is empty or broken")
	}
	return out
}

// lookup follows a path of map keys and returns the value found, if any.
func lookup(obj map[string]any, keys ...string) (any, bool) {
	var cur any = obj
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func TestHelmReleases_pinExactVersion(t *testing.T) {
	for _, d := range helmReleases(t, loadDocs(t)) {
		name, _ := lookup(d.obj, "metadata", "name")
		v, ok := lookup(d.obj, "spec", "chart", "spec", "version")
		s, isString := v.(string)
		if !ok || !isString || !exactVersion.MatchString(s) {
			t.Errorf("%s: HelmRelease %v: spec.chart.spec.version %v is not an exact version", d.file, name, v)
		}
	}
}

// collectImages appends every string value found under a key named "image".
func collectImages(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if s, ok := child.(string); ok && k == "image" {
				*out = append(*out, s)
				continue
			}
			collectImages(child, out)
		}
	case []any:
		for _, child := range x {
			collectImages(child, out)
		}
	}
}

func TestImages_noLatestTag(t *testing.T) {
	docs := loadDocs(t)
	helmReleases(t, docs)
	for _, d := range docs {
		var images []string
		collectImages(d.obj, &images)
		for _, img := range images {
			// A whole-value Flux substitution (the operator image) is a tag
			// computed by `jazo install`, not a pin of this tree.
			if substitution.MatchString(img) {
				continue
			}
			ref := img
			if i := strings.Index(ref, "@"); i >= 0 {
				ref = ref[:i]
			}
			last := ref[strings.LastIndex(ref, "/")+1:]
			i := strings.LastIndex(last, ":")
			if i < 0 {
				t.Errorf("%s: image %q has no tag", d.file, img)
				continue
			}
			if last[i+1:] == "latest" {
				t.Errorf("%s: image %q uses the latest tag", d.file, img)
			}
		}
	}
}

// versionsDoc returns platform-core/VERSIONS.md.
func versionsDoc(t *testing.T) string {
	t.Helper()
	return string(readEmbedded(t, "platform-core/VERSIONS.md"))
}

func TestKEDA_pinned(t *testing.T) {
	var found bool
	for _, d := range helmReleases(t, loadDocs(t)) {
		if name, _ := lookup(d.obj, "metadata", "name"); name != "keda" {
			continue
		}
		found = true
		if ns, _ := lookup(d.obj, "metadata", "namespace"); ns != "keda" {
			t.Errorf("HelmRelease keda: namespace %v, want keda", ns)
		}
		if c, _ := lookup(d.obj, "spec", "chart", "spec", "chart"); c != "keda" {
			t.Errorf("HelmRelease keda: chart %v, want keda", c)
		}
		if v, _ := lookup(d.obj, "spec", "chart", "spec", "version"); v != "2.21.0" {
			t.Errorf("HelmRelease keda: version %v, want 2.21.0", v)
		}
		if r, _ := lookup(d.obj, "spec", "chart", "spec", "sourceRef", "name"); r != "kedacore" {
			t.Errorf("HelmRelease keda: sourceRef %v, want kedacore", r)
		}
		if c, _ := lookup(d.obj, "spec", "install", "crds"); c != "CreateReplace" {
			t.Errorf("HelmRelease keda: install.crds %v, want CreateReplace", c)
		}
	}
	if !found {
		t.Fatal("no HelmRelease keda")
	}
	doc := versionsDoc(t)
	for _, want := range []string{
		"https://kedacore.github.io/charts",
		"ghcr.io/kedacore/keda:2.21.0",
		"ghcr.io/kedacore/keda-metrics-apiserver:2.21.0",
		"ghcr.io/kedacore/keda-admission-webhooks:2.21.0",
		"jazo/operator:",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
}

// TestOperator_imageFlagsListed checks that the images the operator renders
// (passed as --llamacpp-image, --curl-image and --vllm-image) are pinned, listed in
// VERSIONS.md and equal to the operator's built-in defaults.
func TestOperator_imageFlagsListed(t *testing.T) {
	doc := versionsDoc(t)
	flags := map[string]bool{"--llamacpp-image": false, "--curl-image": false, "--vllm-image": false}
	defaults := map[string]string{
		"--llamacpp-image": modeldeployment.DefaultLlamaCppImage,
		"--curl-image":     modeldeployment.DefaultCurlImage,
		"--vllm-image":     modeldeployment.DefaultVLLMImage,
	}
	for flag, img := range defaults {
		if !strings.Contains(doc, "`"+img+"`") {
			t.Errorf("operator default for %s (%s) is not listed in VERSIONS.md", flag, img)
		}
	}
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "Deployment" {
			continue
		}
		if name, _ := lookup(d.obj, "metadata", "name"); name != "jazo-operator" {
			continue
		}
		v, _ := lookup(d.obj, "spec", "template", "spec", "containers")
		containers, _ := v.([]any)
		for _, c := range containers {
			m, _ := c.(map[string]any)
			args, _ := m["args"].([]any)
			for _, a := range args {
				s, _ := a.(string)
				flag, img, ok := strings.Cut(s, "=")
				if _, known := flags[flag]; !ok || !known {
					continue
				}
				flags[flag] = true
				tag := img[strings.LastIndex(img, ":")+1:]
				if !strings.Contains(img, ":") || tag == "latest" {
					t.Errorf("operator %s=%s is not pinned", flag, img)
				}
				if !strings.Contains(doc, "`"+img+"`") {
					t.Errorf("operator %s=%s is not listed in VERSIONS.md", flag, img)
				}
				if img != defaults[flag] {
					t.Errorf("operator %s=%s differs from the operator default %s", flag, img, defaults[flag])
				}
			}
		}
	}
	for f, seen := range flags {
		if !seen {
			t.Errorf("Deployment jazo-operator does not set %s", f)
		}
	}
}

// scalewayWebhookChart is the chart version of scaleway-certmanager-webhook
// (application v0.1.3; the chart itself has no 0.1.3 release).
const scalewayWebhookChart = "0.4.3"

func TestScalewayWebhook_pinned(t *testing.T) {
	doc := versionsDoc(t)
	for _, want := range []string{
		"`scaleway/scaleway-certmanager-webhook` (https://helm.scw.cloud/)",
		"`" + scalewayWebhookChart + "`",
		"docker.io/scaleway/cert-manager-webhook-scaleway:v0.1.3",
		"| `scaleway` | https | https://helm.scw.cloud/ (déclaré par `infrastructure/configs/cloud-dns01/scaleway-webhook.yaml`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
}

// kaiImages are the images KAI Scheduler v0.18.7 runs with the values of
// components/kai: the operator and the hook Jobs, then the services the
// operator deploys from the chart's Config (nodeScaleAdjuster is disabled; the
// numa exporter is not deployed without a shard that asks for it, but is listed
// because the chart renders its image).
var kaiImages = []string{
	"operator", "helm-hooks", "scheduler", "binder", "resourcereservation",
	"podgrouper", "podgroupcontroller", "queuecontroller", "admission",
	"numa-placement-exporter",
}

// TestKAI_pinned checks that KAI Scheduler is installed from the cloud profile
// only: pinned chart, GPU sharing mode, own namespace created by the release,
// root queue jazo, and its images listed in VERSIONS.md.
func TestKAI_pinned(t *testing.T) {
	docs := loadDocs(t)
	var found bool
	for _, d := range helmReleases(t, docs) {
		if name, _ := lookup(d.obj, "metadata", "name"); name != "kai-scheduler" {
			continue
		}
		found = true
		for path, want := range map[string]any{
			"spec.chart.spec.chart":                             "kai-scheduler",
			"spec.chart.spec.version":                           "v0.18.7",
			"spec.chart.spec.sourceRef.name":                    "kai-scheduler",
			"spec.targetNamespace":                              "kai-scheduler",
			"spec.install.createNamespace":                      true,
			"spec.install.crds":                                 "CreateReplace",
			"spec.upgrade.crds":                                 "CreateReplace",
			"spec.values.global.gpuSharingMode":                 "NonMemoryEnforced",
			"spec.values.binder.cdiEnabled":                     true,
			"spec.values.admission.gpuFractionRuntimeClassName": "nvidia",
		} {
			if got, _ := lookup(d.obj, strings.Split(path, ".")...); got != want {
				t.Errorf("HelmRelease kai-scheduler: %s = %v, want %v", path, got, want)
			}
		}
		if !strings.HasPrefix(d.file, "platform-core/components/kai/") {
			t.Errorf("HelmRelease kai-scheduler is in %s, want components/kai", d.file)
		}
	}
	if !found {
		t.Fatal("no HelmRelease kai-scheduler")
	}
	for _, d := range docs {
		if d.obj["kind"] == "HelmRepository" {
			if name, _ := lookup(d.obj, "metadata", "name"); name == "kai-scheduler" {
				if u, _ := lookup(d.obj, "spec", "url"); u != "oci://ghcr.io/kai-scheduler/kai-scheduler" {
					t.Errorf("HelmRepository kai-scheduler: url %v", u)
				}
				if ty, _ := lookup(d.obj, "spec", "type"); ty != "oci" {
					t.Errorf("HelmRepository kai-scheduler: type %v, want oci", ty)
				}
			}
		}
		// The local profile must never install KAI: platform-apps applies
		// components/kustomization.yaml, so it must not list components/kai.
		if d.file == "platform-core/components/kustomization.yaml" {
			for _, r := range strs(d.obj, "resources") {
				if strings.Contains(r, "kai") {
					t.Errorf("components/kustomization.yaml lists %q: KAI belongs to the cloud profile only (clusters/cloud/kai.yaml)", r)
				}
			}
		}
	}

	doc := versionsDoc(t)
	for _, want := range []string{"oci://ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler", "`v0.18.7`"} {
		if !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
	for _, img := range kaiImages {
		if want := "ghcr.io/kai-scheduler/kai-scheduler/" + img + ":v0.18.7"; !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
}

// TestKAI_rootQueue checks the root queue jazo of the tenant queues: no parent,
// unlimited GPU, CPU and memory.
func TestKAI_rootQueue(t *testing.T) {
	var queues []map[string]any
	for _, d := range loadDocs(t) {
		if d.obj["kind"] == "Queue" && d.obj["apiVersion"] == "scheduling.run.ai/v2" {
			if !strings.HasPrefix(d.file, "platform-core/infrastructure/configs/cloud-kai/") {
				t.Errorf("Queue %v declared in %s: only cloud-kai may carry a static queue (tenant queues belong to the operator)", d.obj["metadata"], d.file)
			}
			queues = append(queues, d.obj)
		}
	}
	if len(queues) != 1 {
		t.Fatalf("%d static Queue, want 1 (the root queue jazo)", len(queues))
	}
	q := queues[0]
	if name, _ := lookup(q, "metadata", "name"); name != "jazo" {
		t.Errorf("queue name %v, want jazo", name)
	}
	if p, ok := lookup(q, "spec", "parentQueue"); ok {
		t.Errorf("root queue has parentQueue %v, want none", p)
	}
	for _, res := range []string{"gpu", "cpu", "memory"} {
		for f, want := range map[string]float64{"quota": -1, "limit": -1, "overQuotaWeight": 1} {
			if got, _ := lookup(q, "spec", "resources", res, f); got != want {
				t.Errorf("root queue spec.resources.%s.%s = %v, want %v", res, f, got, want)
			}
		}
	}
}

// TestKAI_priorityClass checks that the vLLM pods use a PriorityClass shipped
// with cloud-kai whose value is below 100: KAI Scheduler treats 100 and above
// as non-preemptible, which forbids running over the queue quota and being
// reclaimed (the chart class "inference", 125, did).
func TestKAI_priorityClass(t *testing.T) {
	name := modeldeployment.KAIPriorityClass
	if name != "jazo-inference" {
		t.Errorf("operator priority class %q, want jazo-inference", name)
	}
	var found int
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "PriorityClass" {
			continue
		}
		if !strings.HasPrefix(d.file, "platform-core/infrastructure/configs/cloud-kai/") {
			t.Errorf("PriorityClass declared in %s: only cloud-kai ships one", d.file)
		}
		if n, _ := lookup(d.obj, "metadata", "name"); n != name {
			continue
		}
		found++
		v, ok := lookup(d.obj, "value")
		if !ok {
			t.Fatalf("PriorityClass %s has no value", name)
		}
		if f, isNum := v.(float64); !isNum || f >= 100 {
			t.Errorf("PriorityClass %s value %v, want below 100 (KAI: >= 100 is non-preemptible)", name, v)
		}
		if g, _ := lookup(d.obj, "globalDefault"); g != false {
			t.Errorf("PriorityClass %s globalDefault %v, want false", name, g)
		}
		if _, has := lookup(d.obj, "preemptionPolicy"); has {
			t.Errorf("PriorityClass %s sets preemptionPolicy, want the default", name)
		}
	}
	if found != 1 {
		t.Errorf("%d PriorityClass %s in platform-core, want 1", found, name)
	}
	// The raw files are walked above: the render only carries the class when
	// the kustomization lists its file.
	for _, d := range loadDocs(t) {
		if d.file == "platform-core/infrastructure/configs/cloud-kai/kustomization.yaml" {
			if !slices.Contains(strs(d.obj, "resources"), "priorityclass-jazo-inference.yaml") {
				t.Errorf("%s does not list priorityclass-jazo-inference.yaml", d.file)
			}
			return
		}
	}
	t.Error("no cloud-kai/kustomization.yaml")
}

// TestDCGM_pinned checks that the DCGM exporter is installed from the cloud
// profile only (Kustomization gpu-metrics, path components/dcgm) with the
// ServiceMonitor enabled and the GPU node selector, and listed in VERSIONS.md.
// The local profile runs components/fake-dcgm instead, on the operator image.
// Its image has an arm64 build (docker manifest inspect, 11 November 2026): no
// named exception.
func TestDCGM_pinned(t *testing.T) {
	docs := loadDocs(t)
	var found bool
	for _, d := range helmReleases(t, docs) {
		if name, _ := lookup(d.obj, "metadata", "name"); name != "dcgm-exporter" {
			continue
		}
		found = true
		for path, want := range map[string]any{
			"metadata.namespace":                 "jazo-monitoring",
			"spec.chart.spec.chart":              "dcgm-exporter",
			"spec.chart.spec.version":            "4.9.0",
			"spec.chart.spec.sourceRef.name":     "dcgm-exporter",
			"spec.values.serviceMonitor.enabled": true,
			"spec.values.runtimeClassName":       "nvidia",
			"spec.values.nodeSelector":           map[string]any{"nvidia.com/gpu.present": "true"},
			"spec.values.tolerations":            []any{map[string]any{"key": "nvidia.com/gpu", "operator": "Exists"}},
		} {
			if got, _ := lookup(d.obj, strings.Split(path, ".")...); !reflect.DeepEqual(got, want) {
				t.Errorf("HelmRelease dcgm-exporter: %s = %v, want %v", path, got, want)
			}
		}
		// The metric list is JAZO's own: no profiling field (Kapsule's exporter
		// already watches them), and the five metrics J3 reads (those of the
		// fake exporter, internal/fakedcgm, and of dcgm_names_test.go).
		list, _ := lookup(d.obj, "spec", "values", "customMetrics")
		csv, _ := list.(string)
		if csv == "" {
			t.Error("HelmRelease dcgm-exporter: spec.values.customMetrics is empty")
		}
		for _, l := range strings.Split(csv, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "DCGM_FI_PROF_") {
				t.Errorf("customMetrics holds a profiling field: %s", l)
			}
		}
		for _, name := range []string{
			"DCGM_FI_DEV_GPU_UTIL_RATIO", "DCGM_FI_DEV_FB_USED_BYTES", "DCGM_FI_DEV_FB_FREE_BYTES",
			"DCGM_FI_DEV_BOARD_POWER_WATTS", "DCGM_FI_DEV_GPU_TEMP_CELSIUS",
		} {
			if !strings.Contains("\n"+csv, "\n"+name+",") {
				t.Errorf("customMetrics lacks %s", name)
			}
		}
		if !strings.HasPrefix(d.file, "platform-core/components/dcgm/") {
			t.Errorf("HelmRelease dcgm-exporter is in %s, want components/dcgm", d.file)
		}
	}
	if !found {
		t.Fatal("no HelmRelease dcgm-exporter")
	}
	for _, d := range docs {
		if d.obj["kind"] == "HelmRepository" {
			if name, _ := lookup(d.obj, "metadata", "name"); name == "dcgm-exporter" {
				if u, _ := lookup(d.obj, "spec", "url"); u != "https://nvidia.github.io/dcgm-exporter/helm-charts" {
					t.Errorf("HelmRepository dcgm-exporter: url %v", u)
				}
			}
		}
		// The ServiceMonitor CRD comes from platform-apps: both exporters are
		// applied by gpu-metrics, never by platform-apps.
		if d.file == "platform-core/components/kustomization.yaml" {
			for _, r := range strs(d.obj, "resources") {
				if strings.Contains(r, "dcgm") {
					t.Errorf("components/kustomization.yaml lists %q: the exporters belong to the Kustomization gpu-metrics", r)
				}
			}
		}
		// The fake exporter reuses the operator image (ADR 0004).
		if d.obj["kind"] == "Deployment" && strings.HasPrefix(d.file, "platform-core/components/fake-dcgm/") {
			var images []string
			collectImages(d.obj, &images)
			if len(images) != 1 || images[0] != "${JAZO_OPERATOR_IMAGE}" {
				t.Errorf("fake-dcgm images %v, want [${JAZO_OPERATOR_IMAGE}]", images)
			}
		}
	}
	doc := versionsDoc(t)
	for _, want := range []string{
		"https://nvidia.github.io/dcgm-exporter/helm-charts",
		"nvcr.io/nvidia/k8s/dcgm-exporter:4.9.0",
		"| `dcgm-exporter` | https |",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("VERSIONS.md does not mention %s", want)
		}
	}
}
