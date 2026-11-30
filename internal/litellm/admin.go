// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package litellm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Team is a LiteLLM team.
type Team struct {
	ID, Alias string
	Models    []string
	Blocked   bool
}

// KeyRequest describes a virtual key to generate. An empty Duration means no expiry.
type KeyRequest struct {
	TeamID, Alias string
	Models        []string
	Duration      string
}

// KeyInfo is the subset of /key/info the operator needs.
type KeyInfo struct {
	Alias, TeamID string
	Models        []string
	Expires       *time.Time
}

// Model is a model deployment registered in the proxy. ID is deterministic and chosen by the caller.
type Model struct {
	ID, Name, Provider, APIBase string
	// Upstream is the model name sent to the engine (litellm_params.model =
	// Provider + "/" + Upstream); empty means Name. A vLLM server answers only
	// to its --served-model-name, whatever name LiteLLM serves.
	Upstream string
	// Mode is model_info.mode: ModeEmbedding for an embedding model, empty
	// (LiteLLM's default, chat) otherwise.
	Mode   string
	Params map[string]string
	// MaxTokens is litellm_params.max_tokens: the answer length the proxy
	// sends to the engine when the caller sets none; 0 sets none.
	MaxTokens int
	// ReasoningEffort is litellm_params.reasoning_effort: the reasoning
	// effort the proxy sends when the caller sets none; empty sets none.
	ReasoningEffort string
}

// ModeEmbedding is the model_info.mode of an embedding model: LiteLLM health
// checks it on /v1/embeddings and lists it as such.
const ModeEmbedding = "embedding"

// upstream is the model name the engine of m is asked for.
func (m Model) upstream() string {
	if m.Upstream != "" {
		return m.Upstream
	}
	return m.Name
}

// AdminAPI is the administration surface used by the operator reconcilers.
type AdminAPI interface {
	UpsertTeam(ctx context.Context, t Team) error
	DeleteTeam(ctx context.Context, id string) error
	TeamInfo(ctx context.Context, id string) (Team, error)
	BlockTeam(ctx context.Context, id string, blocked bool) error
	CreateKey(ctx context.Context, r KeyRequest) (string, error)
	KeyInfo(ctx context.Context, secret string) (KeyInfo, error)
	UpdateKeyModels(ctx context.Context, secret string, models []string) error
	DeleteKeyByAlias(ctx context.Context, alias string) error
	UpsertModel(ctx context.Context, m Model) error
	DeleteModel(ctx context.Context, id string) error
	ListModels(ctx context.Context) ([]Model, error)
}

var _ AdminAPI = (*Client)(nil)

// IsNotFound reports whether err is a 404 answer.
func IsNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

// IsUnavailable reports whether err is a 5xx answer or a transport failure.
func IsUnavailable(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status >= 500
	}
	var ue *url.Error
	return errors.As(err, &ue)
}

// UpsertTeam creates the team, or updates it when it already exists.
func (c *Client) UpsertTeam(ctx context.Context, t Team) error {
	path := "/team/new"
	if _, err := c.TeamInfo(ctx, t.ID); err == nil {
		path = "/team/update"
	} else if !IsNotFound(err) {
		return err
	}
	models := t.Models
	if models == nil {
		models = []string{}
	}
	var out map[string]any
	return c.call(ctx, http.MethodPost, path, map[string]any{
		"team_id": t.ID, "team_alias": t.Alias, "models": models, "blocked": t.Blocked,
	}, &out)
}

// DeleteTeam removes a team; a missing team is not an error.
func (c *Client) DeleteTeam(ctx context.Context, id string) error {
	var out any
	err := c.call(ctx, http.MethodPost, "/team/delete", map[string]any{"team_ids": []string{id}}, &out)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// TeamInfo returns the team, or an error satisfying IsNotFound.
func (c *Client) TeamInfo(ctx context.Context, id string) (Team, error) {
	var out struct {
		TeamInfo struct {
			ID      string   `json:"team_id"`
			Alias   string   `json:"team_alias"`
			Models  []string `json:"models"`
			Blocked bool     `json:"blocked"`
		} `json:"team_info"`
	}
	if err := c.call(ctx, http.MethodGet, "/team/info?team_id="+url.QueryEscape(id), nil, &out); err != nil {
		return Team{}, err
	}
	i := out.TeamInfo
	return Team{ID: i.ID, Alias: i.Alias, Models: i.Models, Blocked: i.Blocked}, nil
}

// BlockTeam blocks or unblocks a team.
func (c *Client) BlockTeam(ctx context.Context, id string, blocked bool) error {
	path := "/team/unblock"
	if blocked {
		path = "/team/block"
	}
	var out any
	return c.call(ctx, http.MethodPost, path, map[string]string{"team_id": id}, &out)
}

// CreateKey generates a virtual key and returns its secret.
func (c *Client) CreateKey(ctx context.Context, r KeyRequest) (string, error) {
	models := r.Models
	if models == nil {
		models = []string{}
	}
	payload := map[string]any{"team_id": r.TeamID, "key_alias": r.Alias, "models": models}
	if r.Duration != "" {
		payload["duration"] = r.Duration
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := c.call(ctx, http.MethodPost, "/key/generate", payload, &out); err != nil {
		return "", err
	}
	if out.Key == "" {
		return "", fmt.Errorf("generate key: empty key in response")
	}
	return out.Key, nil
}

// KeyInfo looks a key up by its secret.
func (c *Client) KeyInfo(ctx context.Context, secret string) (KeyInfo, error) {
	var out struct {
		Info struct {
			Alias   string     `json:"key_alias"`
			TeamID  string     `json:"team_id"`
			Models  []string   `json:"models"`
			Expires *time.Time `json:"expires"`
		} `json:"info"`
	}
	if err := c.call(ctx, http.MethodGet, "/key/info?key="+url.QueryEscape(secret), nil, &out); err != nil {
		var se *StatusError
		if errors.As(err, &se) && secret != "" {
			se.Body = strings.ReplaceAll(se.Body, secret, "***")
		}
		return KeyInfo{}, err
	}
	i := out.Info
	return KeyInfo{Alias: i.Alias, TeamID: i.TeamID, Models: i.Models, Expires: i.Expires}, nil
}

// UpdateKeyModels replaces the models of the key in place (POST /key/update):
// the secret stays valid. An unknown key is an error satisfying IsNotFound.
func (c *Client) UpdateKeyModels(ctx context.Context, secret string, models []string) error {
	if models == nil {
		models = []string{}
	}
	var out any
	err := c.call(ctx, http.MethodPost, "/key/update", map[string]any{"key": secret, "models": models}, &out)
	var se *StatusError
	if errors.As(err, &se) && secret != "" {
		se.Body = strings.ReplaceAll(se.Body, secret, "***")
	}
	return err
}

// DeleteKeyByAlias removes the key with the alias; a missing key is not an error.
func (c *Client) DeleteKeyByAlias(ctx context.Context, alias string) error {
	var out any
	err := c.call(ctx, http.MethodPost, "/key/delete", map[string]any{"key_aliases": []string{alias}}, &out)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// UpsertModel registers the model. A deployment with the same ID and the same
// settings is left untouched; one with different settings is replaced.
func (c *Client) UpsertModel(ctx context.Context, m Model) error {
	existing, err := c.ListModels(ctx)
	if err != nil {
		return err
	}
	for _, e := range existing {
		if e.ID != m.ID {
			continue
		}
		if ModelCovers(e, m) {
			return nil
		}
		if err := c.DeleteModel(ctx, m.ID); err != nil {
			return err
		}
		break
	}
	params := map[string]any{
		"model": m.Provider + "/" + m.upstream(), "api_base": m.APIBase, "api_key": "none",
	}
	for k, v := range m.Params {
		params[k] = v
	}
	// A number, not a string: the proxy forwards the value as it is.
	if m.MaxTokens > 0 {
		params[paramMaxTokens] = m.MaxTokens
	}
	if m.ReasoningEffort != "" {
		params[paramReasoningEffort] = m.ReasoningEffort
	}
	info := map[string]string{"id": m.ID}
	if m.Mode != "" {
		info["mode"] = m.Mode
	}
	var out any
	return c.call(ctx, http.MethodPost, "/model/new", map[string]any{
		"model_name":     m.Name,
		"litellm_params": params,
		"model_info":     info,
	}, &out)
}

// ModelCovers reports whether the registered model e carries every setting of want.
// The proxy adds defaults of its own, so extra parameters on e are ignored, as
// is the mode of e when want sets none. The serving defaults (MaxTokens,
// ReasoningEffort) are compared exactly instead: the proxy sets neither by
// itself (LiteLLM 1.108.2), and a default removed from want must leave it.
func ModelCovers(e, want Model) bool {
	if e.Name != want.Name || e.Provider != want.Provider || e.APIBase != want.APIBase || e.upstream() != want.upstream() {
		return false
	}
	if e.MaxTokens != want.MaxTokens || e.ReasoningEffort != want.ReasoningEffort {
		return false
	}
	if want.Mode != "" && e.Mode != want.Mode {
		return false
	}
	for k, v := range want.Params {
		if e.Params[k] != v {
			return false
		}
	}
	return true
}

// litellm_params of the serving defaults.
const (
	paramMaxTokens       = "max_tokens"
	paramReasoningEffort = "reasoning_effort"
)

// unusableMaxTokens is the MaxTokens of a registered model whose max_tokens
// is not what UpsertModel writes: no wanted model has it, so ModelCovers
// fails and the next upsert replaces the deployment.
const unusableMaxTokens = -1

// maxTokensOf reads litellm_params.max_tokens: 0 when absent, the positive
// integer UpsertModel wrote, unusableMaxTokens for anything else. The bound
// is above every value the catalogue accepts (catalog.DefaultMaxTokensLimit),
// so a model the operator registered is always read back as written.
func maxTokensOf(v any) int {
	if v == nil {
		return 0
	}
	f, ok := v.(float64)
	if !ok || f < 1 || f > math.MaxInt32 || f != math.Trunc(f) {
		return unusableMaxTokens
	}
	return int(f)
}

// reasoningEffortOf reads litellm_params.reasoning_effort: empty when absent,
// the string UpsertModel wrote, and for any other JSON value its text between
// brackets, which no wanted model carries.
func reasoningEffortOf(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		if s != "" {
			return s
		}
	}
	return fmt.Sprintf("[%v]", v)
}

// DeleteModel removes a model deployment; a missing one is not an error.
func (c *Client) DeleteModel(ctx context.Context, id string) error {
	var out any
	err := c.call(ctx, http.MethodPost, "/model/delete", map[string]string{"id": id}, &out)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// ListModels returns the model deployments registered in the proxy.
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	var out struct {
		Data []struct {
			Name   string         `json:"model_name"`
			Params map[string]any `json:"litellm_params"`
			Info   struct {
				ID   string `json:"id"`
				Mode string `json:"mode"`
			} `json:"model_info"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/model/info", nil, &out); err != nil {
		return nil, err
	}
	models := make([]Model, 0, len(out.Data))
	for _, d := range out.Data {
		m := Model{ID: d.Info.ID, Name: d.Name, Mode: d.Info.Mode}
		if full, ok := d.Params["model"].(string); ok {
			if prov, up, found := strings.Cut(full, "/"); found {
				m.Provider = prov
				// Upstream stays empty when it is the name, as UpsertModel takes it.
				if up != d.Name {
					m.Upstream = up
				}
			}
		}
		m.APIBase, _ = d.Params["api_base"].(string)
		m.MaxTokens = maxTokensOf(d.Params[paramMaxTokens])
		m.ReasoningEffort = reasoningEffortOf(d.Params[paramReasoningEffort])
		for k, v := range d.Params {
			if k == "model" || k == "api_base" || k == "api_key" || k == paramMaxTokens || k == paramReasoningEffort || v == nil {
				continue
			}
			if m.Params == nil {
				m.Params = map[string]string{}
			}
			m.Params[k] = fmt.Sprint(v)
		}
		models = append(models, m)
	}
	return models, nil
}
