// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Where the journal is kept (platform-core/components/audit/loki.yaml). No
// route exposes Loki and its NetworkPolicy admits on 3100 only the collector
// and Grafana pods: the CLI reaches it through a Kubernetes port-forward to
// its pod.
const (
	LokiNamespace = "jazo-monitoring"
	// LokiSelector selects the pod of the monolithic Loki (labels of chart
	// grafana-community/loki 21.2.1, the selector of its Service).
	LokiSelector = "app.kubernetes.io/name=loki,app.kubernetes.io/instance=jazo-audit-loki,app.kubernetes.io/component=single-binary"
	LokiPort     = 3100
)

// maxBody bounds the answer of a query (MaxLimit lines of about 500 bytes,
// with the JSON around them).
const maxBody = 64 << 20

// errBodyTooLarge is a 2xx answer longer than the bound of its request.
var errBodyTooLarge = errors.New("réponse de Loki trop volumineuse")

// errUnavailable marks a failure to reach Loki or to read its answer.
var errUnavailable = errors.New("loki unavailable")

// maxErrorBody bounds the part of an error answer kept in a StatusError.
const maxErrorBody = 512

// StatusError is a non-2xx answer of Loki. Its text carries the status only;
// Body (at most 512 bytes) is for a log line, never for a response.
type StatusError struct {
	Status int
	What   string
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("réponse HTTP %d de Loki à %s", e.Status, e.What)
}

// IsUnavailable reports whether err says Loki cannot answer for now: it was
// not reached, did not answer in time, answered 5xx or an answer that could
// not be read. Any other failure (a 4xx to a query the caller built, an answer
// that does not decode) is not a matter of waiting.
func IsUnavailable(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status >= 500
	}
	return errors.Is(err, errUnavailable)
}

// Client reads and erases the journal through the HTTP API of Loki.
type Client struct {
	// BaseURL is the address of Loki, e.g. http://127.0.0.1:54321.
	BaseURL string
	HTTP    *http.Client
	// OnUndecodable, when set, receives the number of lines of a Query that
	// are not an audit entry (they are left out of the result).
	OnUndecodable func(n int)
}

// Query returns the entries selected by f, newest first.
//
// Delivery to the journal is at least once (LiteLLM retries a batch), so an
// entry may be stored more than once: Query keeps the most recent copy of
// each id. It asks Loki for twice the limit (at most MaxLimit) and keeps the
// limit after removing the copies, so the result has fewer entries than the
// limit only when the period has fewer, or when copies fill more than half
// of the lines read.
func (c *Client) Query(ctx context.Context, f Filter) ([]Entry, error) {
	q, err := f.LogQL()
	if err != nil {
		return nil, err
	}
	until := f.Until
	if until.IsZero() {
		until = time.Now()
	}
	since := f.Since
	if since.IsZero() {
		since = until.Add(-time.Hour)
	}
	limit := f.limit()
	params := url.Values{
		"query":     {q},
		"direction": {"backward"},
		"start":     {strconv.FormatInt(since.UnixNano(), 10)},
		"end":       {strconv.FormatInt(until.UnixNano(), 10)},
		"limit":     {strconv.Itoa(min(2*limit, MaxLimit))},
	}
	raw, err := c.do(ctx, http.MethodGet, "/loki/api/v1/query_range", params, "la consultation du journal")
	if err != nil {
		return nil, err
	}
	var res struct {
		Data struct {
			Result []struct {
				Values [][]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("réponse de Loki illisible : %w", err)
	}
	type line struct {
		ns    int64
		entry Entry
	}
	var lines []line
	undecodable := 0
	for _, s := range res.Data.Result {
		for _, v := range s.Values {
			var ts, body string
			var l line
			if len(v) < 2 || json.Unmarshal(v[0], &ts) != nil || json.Unmarshal(v[1], &body) != nil ||
				json.Unmarshal([]byte(body), &l.entry) != nil {
				undecodable++
				continue
			}
			if l.ns, err = strconv.ParseInt(ts, 10, 64); err != nil {
				undecodable++
				continue
			}
			lines = append(lines, l)
		}
	}
	if undecodable > 0 && c.OnUndecodable != nil {
		c.OnUndecodable(undecodable)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ns > lines[j].ns })
	seen := map[string]bool{}
	entries := []Entry{}
	for _, l := range lines {
		if len(entries) == limit {
			break
		}
		// Copies share an id; an entry without one cannot be matched.
		if l.entry.ID != "" {
			if seen[l.entry.ID] {
				continue
			}
			seen[l.entry.ID] = true
		}
		entries = append(entries, l.entry)
	}
	return entries, nil
}

// Erase asks Loki to delete every entry of tenant between from and to. Loki
// requires a start: a zero from means the origin (the Unix epoch). A zero to
// lets Loki use its own clock (a to ahead of it is refused); a non-zero to
// must follow from. The tenant and the period are validated before any
// request; a tenant without entries is erased without error.
//
// The entries leave the answers of Loki when its querier reloads the delete
// requests (every 5 minutes at most). The compactor processes the request
// once, at its first retention pass (every 15 minutes) after
// delete_request_cancel_period (25 minutes) plus one minute, so 26 to 41
// minutes after it in normal operation: it marks the chunks of the index it
// reads then, and their files leave the volume retention_delete_delay (2
// hours) later. A chunk still in the memory of the ingester is not in that
// index: call Flush right after Erase. Entries still on their way to Loki at
// that moment (LiteLLM batch, collector retries) are not covered.
func (c *Client) Erase(ctx context.Context, tenant string, from, to time.Time) error {
	if err := checkTenant(tenant); err != nil {
		return err
	}
	if from.IsZero() {
		from = time.Unix(0, 0)
	}
	if !to.IsZero() && !to.After(from) {
		return fmt.Errorf("période d'effacement invalide : la fin (%s) ne suit pas le début (%s)", to.UTC().Format(time.RFC3339), from.UTC().Format(time.RFC3339))
	}
	params := url.Values{
		"query": {fmt.Sprintf(`{service_name=%s,tenant=%s}`, strconv.Quote(ServiceName), strconv.Quote(tenant))},
		"start": {from.UTC().Format(time.RFC3339)},
	}
	if !to.IsZero() {
		params.Set("end", to.UTC().Format(time.RFC3339))
	}
	_, err := c.do(ctx, http.MethodPost, "/loki/api/v1/delete", params, "la demande d'effacement")
	return err
}

// Flush asks Loki to write to its volume every chunk still in the memory of
// its ingester (POST /flush, all streams). The compactor processes a delete
// request once, on the chunks written and indexed by then. The ingester keeps
// a chunk in memory until it has had no write for 30 minutes
// (chunk_idle_period) or is 2 hours old (max_chunk_age): without the flush,
// the entries of such chunks are written after the request is processed and
// stay on the volume until the end of the retention. Loki answers 204 once the
// writes are queued, not done. Flush reaches only the Loki pod behind BaseURL: Loki runs
// as one replica (J3a).
func (c *Client) Flush(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodPost, "/flush", nil, "l'écriture forcée des entrées récentes")
	return err
}

// do sends a request with params in the query string and returns the body of
// a 2xx answer, read up to maxBody (the rest is dropped); any other status is
// a *StatusError.
func (c *Client) do(ctx context.Context, method, path string, params url.Values, what string) ([]byte, error) {
	raw, err := c.doBounded(ctx, method, path, params, what, maxBody)
	if errors.Is(err, errBodyTooLarge) {
		return raw, nil
	}
	return raw, err
}

// doBounded is do with a bound on the body: an answer longer than limit gives
// errBodyTooLarge (and the first limit bytes).
func (c *Client) doBounded(ctx context.Context, method, path string, params url.Values, what string, limit int64) ([]byte, error) {
	u := c.BaseURL + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("accès à Loki impossible pour %s : %w: %w", what, errUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return nil, &StatusError{Status: resp.StatusCode, What: what, Body: strings.ToValidUTF8(string(head), "")}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("lecture de la réponse de Loki : %w: %w", errUnavailable, err)
	}
	if int64(len(raw)) > limit {
		return raw[:limit], errBodyTooLarge
	}
	return raw, nil
}
