// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"encoding/json"
	"net/http"
)

// Error codes of the closed list; nothing else may appear in an error body.
const (
	CodeUnauthenticated    = "unauthenticated"
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeInvalidRequest     = "invalid_request"
	CodeConflict           = "conflict"
	CodeBackendUnavailable = "backend_unavailable"
	CodeKeyNotIssued       = "key_not_issued"
	CodeInternal           = "internal"
)

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError answers with {"error":{"code":…,"message":…}}. The message is
// French and written by the caller; never pass an internal error text.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Error: errorDetail{Code: code, Message: message}})
}

// writeNotFound is THE "resource not found" answer: the unknown-route handler,
// the authorization middleware (a tenant outside the caller's scope) and the
// handlers (a tenant that does not exist) all call it, so that the three are
// byte-identical (status, headers, body) and a caller cannot tell a tenant it
// may not see from one that does not exist.
func writeNotFound(w http.ResponseWriter) {
	WriteError(w, http.StatusNotFound, CodeNotFound, "Ressource introuvable.")
}
