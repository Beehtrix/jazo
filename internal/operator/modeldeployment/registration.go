// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package modeldeployment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/catalog"
	"jazo.ai/platform/internal/litellm"
)

// LiteLLM providers: llama-server is reached as a plain OpenAI-compatible
// server, vLLM through LiteLLM's hosted_vllm provider.
const (
	providerOpenAI = "openai"
	providerVLLM   = "hosted_vllm"
)

// ModelIDFor is the deterministic LiteLLM model ID of served name of the
// ModelDeployment namespace/name. It hashes the three parts with a separator
// that cannot occur in them, so no two ModelDeployments share an ID: one
// tenant can never re-point or delete the entry of another.
func ModelIDFor(namespace, name, served string) string {
	sum := sha256.Sum256([]byte(namespace + "\x00" + name + "\x00" + served))
	return "md-" + hex.EncodeToString(sum[:])[:20]
}

// ModelID is the LiteLLM model ID of served name of md.
func ModelID(md *v1alpha1.ModelDeployment, served string) string {
	return ModelIDFor(md.Namespace, md.Name, served)
}

// APIBase is the OpenAI-compatible base URL of the server of md, running runtime rt.
func APIBase(md *v1alpha1.ModelDeployment, rt v1alpha1.Runtime) string {
	return Endpoint(md, rt) + "/v1"
}

// litellmModel is the LiteLLM model routing served name to md. A vLLM server
// answers only to its --served-model-name (the ModelDeployment name), so it is
// the upstream model of every name; llama-server keeps the J1 payload
// (openai/<served name>, no upstream). The serving defaults of the catalogue
// entry (answer length, reasoning effort) are parameters of the model: the
// proxy sends them to the engine when the caller sets none.
func litellmModel(md *v1alpha1.ModelDeployment, entry catalog.Entry, rt v1alpha1.Runtime, served string) litellm.Model {
	m := litellm.Model{
		ID: ModelID(md, served), Name: served, Provider: providerOpenAI, APIBase: APIBase(md, rt), Mode: mode(entry),
		MaxTokens: entry.DefaultMaxTokens, ReasoningEffort: entry.DefaultReasoningEffort,
	}
	if rt == v1alpha1.RuntimeVLLM {
		m.Provider, m.Upstream = providerVLLM, md.Name
	}
	return m
}

// mode is the LiteLLM model_info.mode of the catalogue entry: an embedding
// model is registered as such, so LiteLLM routes /v1/embeddings to it
// (litellm_params model openai/<name> against the OpenAI-compatible
// llama-server) and health-checks it with an embedding call.
func mode(entry catalog.Entry) string {
	if entry.Task == catalog.TaskEmbed {
		return litellm.ModeEmbedding
	}
	return ""
}

// registeredBy reports whether the LiteLLM model m was registered by md: its
// ID is the one md gives to the name m serves.
func registeredBy(md *v1alpha1.ModelDeployment, m litellm.Model) bool {
	return m.ID == ModelID(md, m.Name)
}

// register makes LiteLLM route every served name to md: missing or different
// models are upserted, the models md registered for a name it no longer
// serves (alias removed or lost to an older declarer) are deleted. Models
// already in place are left alone.
func (r *Reconciler) register(ctx context.Context, md *v1alpha1.ModelDeployment, entry catalog.Entry, rt v1alpha1.Runtime, served []string) error {
	listed, err := r.LiteLLM.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("list LiteLLM models: %w", err)
	}
	have := map[string]litellm.Model{}
	for _, m := range listed {
		if registeredBy(md, m) {
			have[m.ID] = m
		}
	}
	want := map[string]bool{}
	for _, name := range served {
		m := litellmModel(md, entry, rt, name)
		want[m.ID] = true
		if h, ok := have[m.ID]; ok && litellm.ModelCovers(h, m) {
			continue
		}
		if err := r.LiteLLM.UpsertModel(ctx, m); err != nil {
			return fmt.Errorf("register LiteLLM model %s: %w", m.ID, err)
		}
	}
	for id := range have {
		if want[id] {
			continue
		}
		if err := r.LiteLLM.DeleteModel(ctx, id); err != nil && !litellm.IsNotFound(err) {
			return fmt.Errorf("unregister LiteLLM model %s: %w", id, err)
		}
	}
	return nil
}

// unregister deletes every LiteLLM model md registered.
func (r *Reconciler) unregister(ctx context.Context, md *v1alpha1.ModelDeployment) error {
	listed, err := r.LiteLLM.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("list LiteLLM models: %w", err)
	}
	for _, m := range listed {
		if !registeredBy(md, m) {
			continue
		}
		if err := r.LiteLLM.DeleteModel(ctx, m.ID); err != nil && !litellm.IsNotFound(err) {
			return fmt.Errorf("unregister LiteLLM model %s: %w", m.ID, err)
		}
	}
	return nil
}
