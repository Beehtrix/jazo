// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	platform "jazo.ai/platform"
)

const (
	catalogFile   = "platform-core/models/catalog.yaml"
	localModelRef = "platform-core/models/local/qwen2-5-0-5b.yaml"
	localModelID  = "qwen2.5-0.5b-instruct"
)

// modelCatalog is the subset of models/catalog.yaml this test relies on.
type modelCatalog struct {
	Kind   string `json:"kind"`
	Models []struct {
		Name    string `json:"name"`
		Runtime string `json:"runtime"`
		Task    string `json:"task"`
		Gated   bool   `json:"gated"`
		Source  struct {
			URL      string `json:"url"`
			SHA256   string `json:"sha256"`
			Repo     string `json:"repo"`
			Revision string `json:"revision"`
		} `json:"source"`
	} `json:"models"`
}

// readEmbedded returns an embedded platform-core file or fails the test.
func readEmbedded(t *testing.T, name string) []byte {
	t.Helper()
	data, err := fs.ReadFile(platform.PlatformCore, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

// loadCatalog decodes models/catalog.yaml.
func loadCatalog(t *testing.T) modelCatalog {
	t.Helper()
	var catalog modelCatalog
	if err := yaml.Unmarshal(readEmbedded(t, catalogFile), &catalog); err != nil {
		t.Fatalf("decode %s: %v", catalogFile, err)
	}
	if catalog.Kind != "ModelCatalog" {
		t.Fatalf("%s: kind %q, want ModelCatalog", catalogFile, catalog.Kind)
	}
	return catalog
}

// TestModelDeployments_referenceCatalog checks that every committed
// ModelDeployment names a catalogue entry, and that the local profile serves
// qwen2.5-0.5b-instruct as chat-default.
func TestModelDeployments_referenceCatalog(t *testing.T) {
	catalog := loadCatalog(t)
	known := map[string]bool{}
	for _, m := range catalog.Models {
		switch {
		case m.Gated:
		case m.Runtime == "vllm":
			if m.Source.Repo == "" || m.Source.Revision == "" {
				t.Errorf("%s: entry %q lacks source.repo or source.revision", catalogFile, m.Name)
			}
		case m.Source.URL == "" || m.Source.SHA256 == "":
			t.Errorf("%s: entry %q lacks source.url or source.sha256", catalogFile, m.Name)
		}
		known[m.Name] = true
	}

	readEmbedded(t, localModelRef)
	var local bool
	for _, d := range loadDocs(t) {
		if d.obj["kind"] != "ModelDeployment" {
			continue
		}
		model, _ := lookup(d.obj, "spec", "model")
		s, _ := model.(string)
		if !known[s] {
			t.Errorf("%s: ModelDeployment spec.model %q is not in %s", d.file, s, catalogFile)
		}
		if d.file != localModelRef {
			continue
		}
		local = true
		if name, _ := lookup(d.obj, "metadata", "name"); name != "qwen2-5-0-5b" {
			t.Errorf("%s: name %v, want qwen2-5-0-5b", d.file, name)
		}
		if ns, _ := lookup(d.obj, "metadata", "namespace"); ns != "jazo-models" {
			t.Errorf("%s: namespace %v, want jazo-models", d.file, ns)
		}
		if s != localModelID {
			t.Errorf("%s: spec.model %q, want %q", d.file, s, localModelID)
		}
		v, _ := lookup(d.obj, "spec", "aliases")
		aliases, _ := v.([]any)
		if !slices.Contains(aliases, any("chat-default")) {
			t.Errorf("%s: spec.aliases %v lacks chat-default", d.file, aliases)
		}
	}
	if !local {
		t.Fatalf("%s: no ModelDeployment", localModelRef)
	}
}

// TestCatalog_singleChecksumSource checks that no manifest repeats a model
// URL or SHA-256: the catalogue is their only source, the operator renders
// the download from it.
func TestCatalog_singleChecksumSource(t *testing.T) {
	catalog := loadCatalog(t)
	err := fs.WalkDir(platform.PlatformCore, "platform-core", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == catalogFile || !strings.HasSuffix(p, ".yaml") {
			return err
		}
		data := string(readEmbedded(t, p))
		for _, m := range catalog.Models {
			for _, src := range []string{m.Source.SHA256, m.Source.URL, m.Source.Revision} {
				if src != "" && strings.Contains(data, src) {
					t.Errorf("%s repeats the source of catalogue entry %q", p, m.Name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEmbedDefault_servedInBothProfiles checks the embedding model of the chat
// RAG: each profile declares the shared ModelDeployment embed-default in
// jazo-models, naming an embedding entry of the catalogue (task embed) and
// serving the alias embed-default that Open WebUI calls.
func TestEmbedDefault_servedInBothProfiles(t *testing.T) {
	tasks := map[string]string{}
	for _, m := range loadCatalog(t).Models {
		tasks[m.Name] = m.Task
	}
	for _, profile := range []string{"local", "cloud"} {
		file := "platform-core/models/" + profile + "/embed-default.yaml"
		readEmbedded(t, file)
		var found bool
		for _, d := range loadDocs(t) {
			if d.file != file || d.obj["kind"] != "ModelDeployment" {
				continue
			}
			found = true
			if name, _ := lookup(d.obj, "metadata", "name"); name != "embed-default" {
				t.Errorf("%s: name %v, want embed-default", file, name)
			}
			if ns, _ := lookup(d.obj, "metadata", "namespace"); ns != "jazo-models" {
				t.Errorf("%s: namespace %v, want jazo-models (shared)", file, ns)
			}
			model, _ := lookup(d.obj, "spec", "model")
			if s, _ := model.(string); tasks[s] != "embed" {
				t.Errorf("%s: spec.model %v is not an embedding entry (task embed) of %s", file, model, catalogFile)
			}
			v, _ := lookup(d.obj, "spec", "aliases")
			if aliases, _ := v.([]any); !slices.Contains(aliases, any("embed-default")) {
				t.Errorf("%s: spec.aliases %v lacks embed-default", file, v)
			}
		}
		if !found {
			t.Errorf("%s: no ModelDeployment", file)
		}
		kustomization := string(readEmbedded(t, "platform-core/models/"+profile+"/kustomization.yaml"))
		if !strings.Contains(kustomization, "- embed-default.yaml") {
			t.Errorf("models/%s/kustomization.yaml does not list embed-default.yaml", profile)
		}
	}
}

// historicMainEntry is the only entry whose URL follows main: its SHA-256
// protects the file, and the URL predates the revision pinning of J2d.
const historicMainEntry = "qwen2.5-0.5b-instruct"

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// TestCatalog_versionsRows checks that VERSIONS.md records every deployable
// catalogue entry with its source (URL and SHA-256, or repository and
// revision); gated entries are listed only and have no row.
func TestCatalog_versionsRows(t *testing.T) {
	versions := versionsDoc(t)
	for _, m := range loadCatalog(t).Models {
		if m.Gated {
			continue
		}
		var row string
		for _, line := range strings.Split(versions, "\n") {
			if strings.HasPrefix(line, "| `"+m.Name+"`") {
				row = line
				break
			}
		}
		if row == "" {
			t.Errorf("VERSIONS.md has no row for catalogue entry %q", m.Name)
			continue
		}
		if m.Runtime == "vllm" {
			if !strings.Contains(row, m.Source.Repo) || !strings.Contains(row, "`"+m.Source.Revision+"`") {
				t.Errorf("VERSIONS.md row of %q does not match the catalogue (%s, %s)", m.Name, m.Source.Repo, m.Source.Revision)
			}
			continue
		}
		if !strings.Contains(row, m.Source.URL) || !strings.Contains(row, "`"+m.Source.SHA256+"`") {
			t.Errorf("VERSIONS.md row of %q does not match the catalogue (%s, %s)", m.Name, m.Source.URL, m.Source.SHA256)
		}
	}
}

// TestCatalog_revisionsPinned checks that every vllm weight is pinned to a
// commit and that no URL follows main, except the historic llama.cpp entry.
func TestCatalog_revisionsPinned(t *testing.T) {
	for _, m := range loadCatalog(t).Models {
		if m.Runtime == "vllm" && !m.Gated && !commitSHA.MatchString(m.Source.Revision) {
			t.Errorf("catalogue entry %q: source.revision %q is not a 40 hex digit commit SHA", m.Name, m.Source.Revision)
		}
		if strings.Contains(m.Source.URL, "/resolve/main/") && m.Name != historicMainEntry {
			t.Errorf("catalogue entry %q: URL %s follows main, pin a revision", m.Name, m.Source.URL)
		}
	}
}

// The operator reads the catalogue once at start. Its ConfigMap must carry
// the kustomize content hash in its name, so that a changed catalogue changes
// the pod template and rolls the operator. With a fixed name, an upgrade that
// changes the catalogue leaves the running operator on the old one (seen on
// the lab, 14 November 2026: the Deployment was applied 96 s before the
// ConfigMap, and the new maxNumSeqs of an entry never reached vLLM).
func TestOperatorCatalogConfigMapRollsTheOperator(t *testing.T) {
	var k struct {
		ConfigMapGenerator []struct {
			Name    string `json:"name"`
			Options struct {
				DisableNameSuffixHash bool `json:"disableNameSuffixHash"`
			} `json:"options"`
		} `json:"configMapGenerator"`
	}
	if err := yaml.Unmarshal(readEmbedded(t, "platform-core/product/operator/kustomization.yaml"), &k); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range k.ConfigMapGenerator {
		if g.Name != "jazo-catalog" {
			continue
		}
		found = true
		if g.Options.DisableNameSuffixHash {
			t.Error("configMapGenerator jazo-catalog disables the name suffix hash: a changed catalogue would not restart the operator")
		}
	}
	if !found {
		t.Error("no configMapGenerator named jazo-catalog in product/operator/kustomization.yaml")
	}
}
