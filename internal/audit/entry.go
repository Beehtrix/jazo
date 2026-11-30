// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package audit describes the entries of the audit journal: the closed list of
// fields the OpenTelemetry Collector keeps from each LiteLLM call
// (platform-core/components/audit/collector-config.yaml). Prompts and
// responses are never part of it.
package audit

import "time"

const (
	// PlatformTenant is the tenant of a call made without a LiteLLM team.
	PlatformTenant = "_platform"
	// ServiceName is the service.name resource attribute of every audit entry
	// (Loki label service_name).
	ServiceName = "jazo-audit"
)

// Fields are the JSON keys of an audit entry, in order. The collector writes
// these keys and no other.
var Fields = []string{
	"time", "id", "tenant", "key", "model", "served_model", "backend", "call_type",
	"prompt_tokens", "completion_tokens", "latency_ms", "status",
	"error_code", "error_class", "end_user",
}

// Entry is one audit entry, the body of one log record written by the
// collector.
type Entry struct {
	// Time is the end of the call (LiteLLM endTime).
	Time time.Time `json:"time"`
	// ID is the LiteLLM call id.
	ID string `json:"id"`
	// Tenant is the LiteLLM team id, or PlatformTenant.
	Tenant string `json:"tenant"`
	// Key is the alias of the virtual key used.
	Key string `json:"key"`
	// Model is the model name requested (LiteLLM model group).
	Model string `json:"model"`
	// ServedModel is the model name sent to the backend.
	ServedModel string `json:"served_model"`
	// Backend is the host of the backend API base.
	Backend string `json:"backend"`
	// CallType is the LiteLLM call type (acompletion, aembedding...).
	CallType         string `json:"call_type"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	// LatencyMS is the LiteLLM response time, in milliseconds.
	LatencyMS int64 `json:"latency_ms"`
	// Status is success or failure.
	Status string `json:"status"`
	// ErrorCode and ErrorClass are set on failure (never the error text).
	ErrorCode  string `json:"error_code,omitempty"`
	ErrorClass string `json:"error_class,omitempty"`
	// EndUser is the end-user id passed by the caller, if any.
	EndUser string `json:"end_user,omitempty"`
}
