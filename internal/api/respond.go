// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"jazo.ai/platform/internal/product"
)

// writeJSON answers status with v as a JSON object.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// invalid answers 400 invalid_request with a fixed French sentence.
func invalid(w http.ResponseWriter, message string) {
	WriteError(w, http.StatusBadRequest, CodeInvalidRequest, message)
}

// decodeBody reads the JSON body of a write into dst, a closed struct: the
// media type must be application/json, unknown fields and trailing data are
// refused. It answers 400 itself and reports false when the body is refused.
func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		invalid(w, "Le corps doit être du JSON (Content-Type: application/json).")
		return false
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		invalid(w, "Corps de requête invalide : JSON mal formé, champ inconnu ou valeur d'un mauvais type.")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		invalid(w, "Corps de requête invalide : une seule valeur JSON est attendue.")
		return false
	}
	return true
}

// backendError is THE mapping from a failure of the product layer to a
// response. The Kubernetes or Go error text goes to the log, never to the
// body: every message here is a fixed French sentence.
func backendError(w http.ResponseWriter, log *slog.Logger, r *http.Request, err error) {
	var inv *product.InvalidError
	var taken *product.NameTakenError
	if apierrors.IsForbidden(err) {
		// The Role of the API is not in place yet (the operator has not
		// reconciled the tenant), or a rule is missing: a setup problem the
		// operator of the platform must see, not a fault of the caller.
		log.Error("backend call forbidden to the API", "method", r.Method, "path", r.URL.Path, "error", err)
		WriteError(w, http.StatusServiceUnavailable, CodeBackendUnavailable, "Le cluster n'a pas encore accordé à l'API les droits nécessaires ; réessayez dans un instant.")
		return
	}
	log.Warn("backend call refused or failed", "method", r.Method, "path", r.URL.Path, "error", err)
	switch {
	case apierrors.IsNotFound(err):
		writeNotFound(w)
		return
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err), errors.As(err, &taken):
		WriteError(w, http.StatusConflict, CodeConflict, "Conflit avec l'état actuel de la ressource.")
		return
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err), errors.As(err, &inv):
		WriteError(w, http.StatusBadRequest, CodeInvalidRequest, "Requête refusée : les valeurs fournies ne sont pas acceptées.")
		return
	}
	var netErr net.Error
	switch {
	case product.NotInstalled(err), apierrors.IsServiceUnavailable(err), apierrors.IsTimeout(err),
		apierrors.IsServerTimeout(err), apierrors.IsTooManyRequests(err),
		errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr):
		WriteError(w, http.StatusServiceUnavailable, CodeBackendUnavailable, "Le cluster est momentanément injoignable ; réessayez dans un instant.")
	default:
		WriteError(w, http.StatusInternalServerError, CodeInternal, "Erreur interne.")
	}
}
