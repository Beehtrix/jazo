// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxErasures is the most requests Erasures returns (the newest).
	MaxErasures = 1000
	// maxErasuresBody bounds the answer of GET /loki/api/v1/delete.
	maxErasuresBody = 1 << 20
)

// Erasure is a delete request known to Loki.
type Erasure struct {
	// Tenant is the tenant Client.Erase asked to erase (possibly
	// PlatformTenant); empty when the request is not one Client.Erase writes:
	// Loki has no authentication, so such a request is listed, but its query
	// is never kept.
	Tenant string
	// From and To bound the period of the entries; CreatedAt is when Loki
	// received the request.
	From, To, CreatedAt time.Time
	// Status is "received", "processed" or "N% Complete" (Loki v3.7.9:
	// deletionproto.StatusReceived, StatusProcessed, and the percentage of
	// the shards processed, pkg/compactor/deletion/request_handler.go
	// deleteRequestStatus); anything else is "unknown".
	Status string
}

// erasureQueryRE matches exactly what Erase writes.
var erasureQueryRE = regexp.MustCompile(`^\{service_name=` + regexp.QuoteMeta(strconv.Quote(ServiceName)) + `,tenant="(` + PlatformTenant + `|[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)"\}$`)

// erasureStatusRE is the closed vocabulary of the status of a request.
var erasureStatusRE = regexp.MustCompile(`^(received|processed|(100|[1-9]?[0-9])% Complete)$`)

// Erasures lists the delete requests of Loki (GET /loki/api/v1/delete), newest
// first, at most MaxErasures. The body is read up to 1 MiB; a longer one is an
// error. Loki v3.7.9 answers a JSON list of deletionproto.DeleteRequest
// (request_id, start_time, end_time, query, status, created_at, user_id) whose
// times are model.Time, JSON numbers in seconds with milliseconds.
func (c *Client) Erasures(ctx context.Context) ([]Erasure, error) {
	raw, err := c.doBounded(ctx, http.MethodGet, "/loki/api/v1/delete", nil, "la liste des demandes d'effacement", maxErasuresBody)
	if err != nil {
		return nil, err
	}
	var reqs []struct {
		Start     json.Number `json:"start_time"`
		End       json.Number `json:"end_time"`
		Query     string      `json:"query"`
		Status    string      `json:"status"`
		CreatedAt json.Number `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &reqs); err != nil {
		return nil, fmt.Errorf("réponse de Loki illisible : %w", err)
	}
	out := make([]Erasure, 0, len(reqs))
	for _, r := range reqs {
		e := Erasure{Status: "unknown"}
		var err1, err2, err3 error
		e.From, err1 = lokiTime(r.Start)
		e.To, err2 = lokiTime(r.End)
		e.CreatedAt, err3 = lokiTime(r.CreatedAt)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("réponse de Loki illisible : date d'une demande d'effacement")
		}
		if m := erasureQueryRE.FindStringSubmatch(r.Query); m != nil {
			e.Tenant = m[1]
		}
		if erasureStatusRE.MatchString(r.Status) {
			e.Status = r.Status
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > MaxErasures {
		out = out[:MaxErasures]
	}
	return out, nil
}

// lokiTime reads a model.Time: seconds, with an optional fraction.
func lokiTime(n json.Number) (time.Time, error) {
	s := strings.TrimSpace(n.String())
	if s == "" {
		return time.Time{}, fmt.Errorf("empty time")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1e11 {
		return time.Time{}, fmt.Errorf("invalid time")
	}
	return time.UnixMilli(int64(math.Round(f * 1000))), nil
}
