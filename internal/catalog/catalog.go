// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package catalog reads the model catalogue (platform-core/models/catalog.yaml):
// the models a ModelDeployment may name, with the file to download and its checksum.
package catalog

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// Kind is the kind of the catalogue document.
const Kind = "ModelCatalog"

// DefaultCacheSizeGiB is the size of the model cache volume of an entry that sets none.
const DefaultCacheSizeGiB = 2

// RuntimeLlamaCpp and RuntimeVLLM are the runtimes an entry is packaged for.
const (
	RuntimeLlamaCpp = "llamacpp"
	RuntimeVLLM     = "vllm"
)

// Tasks of a catalogue entry: what the model serves.
const (
	// TaskChat is a chat (completion) model, the default.
	TaskChat = "chat"
	// TaskEmbed is an embedding model, served on /v1/embeddings.
	TaskEmbed = "embed"
)

// FormatMistral is the Mistral AI format of a vllm entry (params.json, tekken
// tokenizer, consolidated weights), which vLLM must be told to read.
const FormatMistral = "mistral"

// ReasoningEfforts are the accepted defaultReasoningEffort values: the
// reasoning_effort values of the OpenAI chat API that an engine of the
// catalogue accepts ("minimal" is refused by all of them, measured on the
// lab, ADR 0013). vLLM v0.32.0 hands the value to the model, which refuses
// the ones it does not know: a value is set for an entry only once measured
// on it ("none" turns the reasoning off where the model can).
var ReasoningEfforts = []string{"none", "low", "medium", "high"}

// DefaultMaxTokensLimit is the largest defaultMaxTokens of any entry, far
// above the context of a model of the catalogue: a vllm entry is bounded by
// its contextLength, a llamacpp entry has no contextLength and is bounded by
// this alone. The LiteLLM client reads back any value up to it.
const DefaultMaxTokensLimit = 1 << 20

// MaxNumSeqsLimit is the largest maxNumSeqs of a vllm entry: the default of
// vLLM v0.32.0 when the option is absent.
const MaxNumSeqsLimit = 1024

// Entry is one model of the catalogue.
type Entry struct {
	// Name is the model identifier named by spec.model of a ModelDeployment.
	Name string
	// Runtime is the runtime the model is packaged for (llamacpp, vllm); empty means any.
	Runtime string
	// Task is what the model serves: TaskChat (the default) or TaskEmbed.
	Task string
	// File is the file name of the model in the cache volume.
	File string
	// URL is where the model file is downloaded from.
	URL string
	// SHA256 is the hex SHA-256 of the model file.
	SHA256 string
	// License is the SPDX identifier of the model licence.
	License string
	// MinGPUMemoryGiB is the GPU memory the model needs; 0 runs on CPU.
	MinGPUMemoryGiB int
	// Gated reports whether the source requires an accepted licence (an access token).
	Gated bool
	// CacheSizeGiB is the size of the model cache volume.
	CacheSizeGiB int
	// Repo is the Hugging Face repository (org/name) a vllm entry downloads from.
	Repo string
	// Revision is the commit SHA of Repo the weights are pinned to (never a branch).
	Revision string
	// Quantization is the vLLM --quantization value (awq); empty for unquantised weights.
	Quantization string
	// ContextLength is the vLLM --max-model-len value.
	ContextLength int
	// Format is the weight and tokenizer format of a vllm entry: empty for the
	// Hugging Face format, FormatMistral for the Mistral AI one.
	Format string
	// ReasoningParser is the vLLM --reasoning-parser value of a reasoning
	// model (it separates the reasoning from the answer); empty for none.
	ReasoningParser string
	// MaxNumSeqs is the vLLM --max-num-seqs value: the number of sequences
	// the server decodes in parallel. 0 keeps the vLLM default; a hybrid
	// model whose per-sequence state is allocated at start needs a bound.
	MaxNumSeqs int
	// DefaultMaxTokens is the answer length, in tokens, the gateway sends to
	// the engine when a caller sets none (the caller's own value always
	// wins); 0 sets none. Reasoning tokens count in it.
	DefaultMaxTokens int
	// DefaultReasoningEffort is the reasoning effort the gateway sends when a
	// caller sets none, one of ReasoningEfforts; empty sets none. Only for an
	// entry with a ReasoningParser.
	DefaultReasoningEffort string
}

// Catalog is a loaded catalogue. The zero value is an empty catalogue.
type Catalog struct {
	entries map[string]Entry
}

// Get returns the entry named name.
func (c Catalog) Get(name string) (Entry, bool) {
	e, ok := c.entries[name]
	return e, ok
}

// Entries returns the entries sorted by name.
func (c Catalog) Entries() []Entry {
	out := make([]Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// document is the YAML form of the catalogue.
type document struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   map[string]any  `json:"metadata"`
	Models     []documentEntry `json:"models"`
}

type documentEntry struct {
	Name    string `json:"name"`
	Runtime string `json:"runtime"`
	Task    string `json:"task"`
	Source  struct {
		URL      string `json:"url"`
		SHA256   string `json:"sha256"`
		File     string `json:"file"`
		Repo     string `json:"repo"`
		Revision string `json:"revision"`
	} `json:"source"`
	License         string `json:"license"`
	Gated           bool   `json:"gated"`
	MinGPUMemoryGiB int    `json:"minGpuMemoryGiB"`
	CacheSizeGiB    int    `json:"cacheSizeGiB"`
	Quantization    string `json:"quantization"`
	ContextLength   int    `json:"contextLength"`
	Format          string `json:"format"`
	ReasoningParser string `json:"reasoningParser"`
	MaxNumSeqs      int    `json:"maxNumSeqs"`

	DefaultMaxTokens       int    `json:"defaultMaxTokens"`
	DefaultReasoningEffort string `json:"defaultReasoningEffort"`
}

var (
	// hfRepo is a Hugging Face repository, org/name.
	hfRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// commitSHA is a full Git commit SHA: a revision that cannot move.
	commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// fileName is a plain file name: it is used in a path of the init container script.
	fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// modelName is the pattern of spec.model in the ModelDeployment CRD: never
	// a "/", reserved for the tenant-scoped names of dedicated instances.
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// reasoningParser is the shape of the parser names vLLM registers
	// (qwen3, openai_gptoss, mistral…): it cannot carry another argument.
	reasoningParser = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// LoadFile loads the catalogue at path.
func LoadFile(p string) (Catalog, error) {
	f, err := os.Open(p)
	if err != nil {
		return Catalog{}, fmt.Errorf("open model catalogue: %w", err)
	}
	defer func() { _ = f.Close() }()
	c, err := Load(f)
	if err != nil {
		return Catalog{}, fmt.Errorf("%s: %w", p, err)
	}
	return c, nil
}

// Load reads and validates a catalogue. Unknown fields are rejected. The file
// of an entry defaults to the last segment of its URL path, its cache size to
// DefaultCacheSizeGiB, its task to TaskChat.
func Load(r io.Reader) (Catalog, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return Catalog{}, fmt.Errorf("read model catalogue: %w", err)
	}
	var doc document
	if err := yaml.UnmarshalStrict(b, &doc); err != nil {
		return Catalog{}, fmt.Errorf("decode model catalogue: %w", err)
	}
	if doc.Kind != Kind {
		return Catalog{}, fmt.Errorf("model catalogue: kind %q, want %s", doc.Kind, Kind)
	}
	c := Catalog{entries: make(map[string]Entry, len(doc.Models))}
	var errs []error
	for i, d := range doc.Models {
		e, err := entry(d)
		if err != nil {
			errs = append(errs, fmt.Errorf("models[%d] %q: %w", i, d.Name, err))
			continue
		}
		if _, dup := c.entries[e.Name]; dup {
			errs = append(errs, fmt.Errorf("models[%d]: duplicate name %q", i, e.Name))
			continue
		}
		c.entries[e.Name] = e
	}
	if err := errors.Join(errs...); err != nil {
		return Catalog{}, fmt.Errorf("model catalogue: %w", err)
	}
	return c, nil
}

func entry(d documentEntry) (Entry, error) {
	e := Entry{
		Name:            d.Name,
		Runtime:         d.Runtime,
		Task:            d.Task,
		File:            d.Source.File,
		URL:             d.Source.URL,
		SHA256:          d.Source.SHA256,
		License:         d.License,
		MinGPUMemoryGiB: d.MinGPUMemoryGiB,
		Gated:           d.Gated,
		CacheSizeGiB:    d.CacheSizeGiB,
		Repo:            d.Source.Repo,
		Revision:        d.Source.Revision,
		Quantization:    d.Quantization,
		ContextLength:   d.ContextLength,
		Format:          d.Format,
		ReasoningParser: d.ReasoningParser,
		MaxNumSeqs:      d.MaxNumSeqs,

		DefaultMaxTokens:       d.DefaultMaxTokens,
		DefaultReasoningEffort: d.DefaultReasoningEffort,
	}
	if !modelName.MatchString(e.Name) {
		return Entry{}, fmt.Errorf("name %q must match %s (no '/')", e.Name, modelName)
	}
	switch e.Task {
	case "":
		e.Task = TaskChat
	case TaskChat, TaskEmbed:
	default:
		return Entry{}, fmt.Errorf("task %q must be %s or %s", e.Task, TaskChat, TaskEmbed)
	}
	switch {
	case e.Gated:
		// Listed only: never deployed, so no source is required.
	case e.Runtime == RuntimeVLLM:
		if err := checkVLLMSource(&e); err != nil {
			return Entry{}, err
		}
	default:
		if err := checkFileSource(&e); err != nil {
			return Entry{}, err
		}
	}
	if err := checkServingDefaults(e); err != nil {
		return Entry{}, err
	}
	if e.CacheSizeGiB == 0 {
		e.CacheSizeGiB = DefaultCacheSizeGiB
	}
	if e.CacheSizeGiB < 0 || e.MinGPUMemoryGiB < 0 {
		return Entry{}, errors.New("cacheSizeGiB and minGpuMemoryGiB must not be negative")
	}
	return e, nil
}

// checkFileSource validates the source of a file entry (llamacpp): a URL and
// its checksum. It sets the default file name.
func checkFileSource(e *Entry) error {
	if e.Repo != "" || e.Revision != "" || e.Quantization != "" || e.ContextLength != 0 || e.Format != "" || e.ReasoningParser != "" || e.MaxNumSeqs != 0 {
		return fmt.Errorf("source.repo, source.revision, quantization, contextLength, format, reasoningParser and maxNumSeqs are for runtime %s only", RuntimeVLLM)
	}
	u, err := url.Parse(e.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("source.url %q is not an http(s) URL", e.URL)
	}
	if !sha256Hex.MatchString(e.SHA256) {
		return fmt.Errorf("source.sha256 %q is not 64 lowercase hex digits", e.SHA256)
	}
	if e.File == "" {
		e.File = path.Base(u.Path)
	}
	if !fileName.MatchString(e.File) {
		return fmt.Errorf("file %q is not a plain file name", e.File)
	}
	return nil
}

// checkServingDefaults validates what the gateway sends when a caller sets
// nothing. A default answer length does not shorten the prompts a vLLM server
// accepts (measured on v0.32.0, ADR 0013: a prompt that leaves less room is
// answered within what is left), so its only bound is the context itself.
func checkServingDefaults(e Entry) error {
	if e.DefaultMaxTokens == 0 && e.DefaultReasoningEffort == "" {
		return nil
	}
	if e.Gated {
		return errors.New("defaultMaxTokens and defaultReasoningEffort are not for a gated entry (never deployed)")
	}
	if e.Task != TaskChat {
		return fmt.Errorf("defaultMaxTokens and defaultReasoningEffort are for task %s only", TaskChat)
	}
	if e.DefaultMaxTokens < 0 || e.DefaultMaxTokens > DefaultMaxTokensLimit {
		return fmt.Errorf("defaultMaxTokens %d must be between 1 and %d (0 or absent sets no default)", e.DefaultMaxTokens, DefaultMaxTokensLimit)
	}
	if e.Runtime == RuntimeVLLM && e.DefaultMaxTokens > e.ContextLength {
		return fmt.Errorf("defaultMaxTokens %d must not exceed contextLength (%d)", e.DefaultMaxTokens, e.ContextLength)
	}
	if e.DefaultReasoningEffort == "" {
		return nil
	}
	if e.ReasoningParser == "" {
		return fmt.Errorf("defaultReasoningEffort needs reasoningParser (a %s entry of a reasoning model)", RuntimeVLLM)
	}
	if !slices.Contains(ReasoningEfforts, e.DefaultReasoningEffort) {
		return fmt.Errorf("defaultReasoningEffort %q must be one of %s", e.DefaultReasoningEffort, strings.Join(ReasoningEfforts, ", "))
	}
	return nil
}

// checkVLLMSource validates a vllm entry: a Hugging Face repository pinned to
// a commit, a context length and a GPU memory request.
func checkVLLMSource(e *Entry) error {
	if e.URL != "" || e.SHA256 != "" || e.File != "" {
		return errors.New("source.url, source.sha256 and source.file are not for a vllm entry; use source.repo and source.revision")
	}
	if !hfRepo.MatchString(e.Repo) {
		return fmt.Errorf("source.repo %q must be a Hugging Face repository org/name", e.Repo)
	}
	if !commitSHA.MatchString(e.Revision) {
		return fmt.Errorf("source.revision %q is not a 40 lowercase hex digit commit SHA", e.Revision)
	}
	if e.ContextLength <= 0 {
		return errors.New("contextLength must be positive for a vllm entry")
	}
	if e.MinGPUMemoryGiB <= 0 {
		return errors.New("minGpuMemoryGiB must be positive for a vllm entry")
	}
	if e.Format != "" && e.Format != FormatMistral {
		return fmt.Errorf("format %q must be empty or %s", e.Format, FormatMistral)
	}
	if e.ReasoningParser != "" && !reasoningParser.MatchString(e.ReasoningParser) {
		return fmt.Errorf("reasoningParser %q must match %s (a vLLM reasoning parser name)", e.ReasoningParser, reasoningParser)
	}
	if e.MaxNumSeqs < 0 || e.MaxNumSeqs > MaxNumSeqsLimit {
		return fmt.Errorf("maxNumSeqs %d must be between 1 and %d (0 or absent keeps the vLLM default)", e.MaxNumSeqs, MaxNumSeqsLimit)
	}
	return nil
}
