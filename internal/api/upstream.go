// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/promql"
)

// The fixed sentences of a backend that cannot answer.
const (
	journalDown = "Le journal d'audit est momentanément injoignable ; réessayez dans un instant."
	metricsDown = "Les métriques sont momentanément injoignables ; réessayez dans un instant."
)

// upstreamError answers a failure of Loki or Prometheus: 503 backend_unavailable
// when it cannot be reached, does not answer in time or answers 5xx, 500
// internal otherwise (a 4xx to a query the API built is our bug: the text of
// the backend is neither in the body nor in the log).
//
// The URL of the failed request holds the query, and so the values of the
// caller (an end user's address), and Loki echoes the query in its parse
// errors: a log line carries the backend, the method, the path, the status
// and the cause without its URL, never the text of the backend.
func upstreamError(w http.ResponseWriter, log *slog.Logger, r *http.Request, backend, down string, err error) {
	var ls *audit.StatusError
	var ps *promql.StatusError
	status := 0
	switch {
	case errors.As(err, &ls):
		status = ls.Status
	case errors.As(err, &ps):
		status = ps.Status
	}
	var netErr net.Error
	if audit.IsUnavailable(err) || promql.IsUnavailable(err) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) {
		log.Warn("backend unavailable", "backend", backend, "method", r.Method, "path", r.URL.Path,
			"status", status, "cause", safeCause(err))
		WriteError(w, http.StatusServiceUnavailable, CodeBackendUnavailable, down)
		return
	}
	log.Error("backend refused a query built by the API", "backend", backend, "method", r.Method, "path", r.URL.Path,
		"status", status, "cause", safeCause(err))
	WriteError(w, http.StatusInternalServerError, CodeInternal, "Erreur interne.")
}

// safeCause describes err without any URL.
func safeCause(err error) string {
	var ue *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.As(err, new(*audit.StatusError)), errors.As(err, new(*promql.StatusError)):
		// Before the url.Error case: the text of a StatusError carries the
		// body of the backend, wherever it is wrapped.
		return "http status"
	case errors.As(err, &ue):
		return truncate(ue.Err.Error(), maxCauseBytes)
	}
	return fmt.Sprintf("%T", err)
}
