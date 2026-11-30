// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package v1alpha1

// ConditionReady is the condition type reporting that an object is reconciled.
const ConditionReady = "Ready"

// ConditionQuotaExceeded is the Tenant condition reporting that the monthly token quota is reached.
const ConditionQuotaExceeded = "QuotaExceeded"

// ConditionPromptStorage is the Tenant condition reporting that
// spec.storePrompts is not implemented: set to False with reason
// ReasonNotImplemented while the field is true, absent otherwise.
const ConditionPromptStorage = "PromptStorage"

// ConditionAliasConflict is the ModelDeployment condition reporting aliases
// owned by an older ModelDeployment, hence not served by this one.
const ConditionAliasConflict = "AliasConflict"

// Reasons set on the Ready condition.
const (
	ReasonReconciled            = "Reconciled"
	ReasonLiteLLMUnavailable    = "LiteLLMUnavailable"
	ReasonKeycloakUnavailable   = "KeycloakUnavailable"
	ReasonAliasConflict         = "AliasConflict"
	ReasonQuotaExceeded         = "QuotaExceeded"
	ReasonUnknownModel          = "UnknownModel"
	ReasonPrometheusUnavailable = "PrometheusUnavailable"
	ReasonNoTenant              = "NoTenant"
	ReasonModelNotAllowed       = "ModelNotAllowed"
	ReasonExpired               = "Expired"
	ReasonSecretConflict        = "SecretConflict"
	ReasonKeyIssueFailed        = "KeyIssueFailed"
	ReasonUnsupportedRuntime    = "UnsupportedRuntime"
	ReasonRegistrationFailed    = "RegistrationFailed"
	ReasonApplyFailed           = "ApplyFailed"
	// ReasonGatedModel: the catalogue entry needs an accepted licence; it is never deployed.
	ReasonGatedModel = "GatedModel"
	// ReasonNoGPUNode: a vLLM ModelDeployment waits for a node labelled nvidia.com/gpu.present=true.
	ReasonNoGPUNode = "NoGPUNode"
	// ReasonInsufficientGPUMemory: the GPU share of a vLLM replica is below the
	// minGpuMemoryGiB of its catalogue entry; nothing is deployed.
	ReasonInsufficientGPUMemory = "InsufficientGPUMemory"
	// ReasonRuntimeCrash: the inference server container keeps failing.
	ReasonRuntimeCrash = "RuntimeCrash"
	// ReasonExportConflict: an ApiKey export target is a Secret the ApiKey does not own.
	ReasonExportConflict = "ExportConflict"
	// ReasonExportNamespaceMissing: the namespace of an ApiKey export target does not exist.
	ReasonExportNamespaceMissing = "ExportNamespaceMissing"
	// ReasonExportFailed: an ApiKey export could not be written or cleaned up.
	ReasonExportFailed = "ExportFailed"
	// ReasonNotImplemented: a requested feature has no effect in this version (PromptStorage).
	ReasonNotImplemented = "NotImplemented"
	// ReasonReservedName: the Tenant name is reserved (platform-admins); nothing is created for it.
	ReasonReservedName = "ReservedName"
)

// Reasons of the events of the chat connection (Tenant events, no condition).
const (
	// ReasonChatConnectionUpdated: the Open WebUI connection now uses the key of the tenant.
	ReasonChatConnectionUpdated = "ChatConnectionUpdated"
	// ReasonChatTenantIgnored: the tenant enables the chat but an older tenant holds the single connection.
	ReasonChatTenantIgnored = "ChatTenantIgnored"
)
