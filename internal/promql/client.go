// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package promql is a minimal Prometheus instant-query client.
package promql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// API is the query surface used by the operator.
type API interface {
	// Scalar evaluates query at the given time. It returns false when the result is an empty vector.
	Scalar(ctx context.Context, query string, at time.Time) (float64, bool, error)
}

// Client queries a Prometheus server.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

var _ API = (*Client)(nil)

// NewClient returns a client for the Prometheus server at baseURL.
func NewClient(baseURL string) *Client {
	return &Client{BaseURL: baseURL, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// maxBody bounds the answer of a query.
const maxBody = 8 << 20

// StatusError is a non-200 answer of the server.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("prometheus query: status %d: %s", e.Status, e.Body)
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

type response struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

// Sample is one series of an instant vector and its value (which may be NaN
// or infinite: Prometheus can answer so).
type Sample struct {
	Labels map[string]string
	Value  float64
}

// instant runs an instant query. at is the evaluation time; zero leaves it to
// the server (now).
func (c *Client) instant(ctx context.Context, query string, at time.Time) (response, error) {
	var out response
	v := url.Values{"query": {query}}
	if !at.IsZero() {
		v.Set("time", strconv.FormatInt(at.Unix(), 10))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/api/v1/query?"+v.Encode(), nil)
	if err != nil {
		return out, err
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return out, fmt.Errorf("prometheus query: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return out, fmt.Errorf("prometheus query: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return out, &StatusError{Status: resp.StatusCode, Body: string(body)}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("prometheus query: decode response: %w", err)
	}
	if out.Status != "success" {
		return out, fmt.Errorf("prometheus query: %s", out.Error)
	}
	return out, nil
}

// Vector evaluates query now and returns the series of its instant vector
// (none: an empty, non-nil slice). Any other result type is an error.
func (c *Client) Vector(ctx context.Context, query string) ([]Sample, error) {
	out, err := c.instant(ctx, query, time.Time{})
	if err != nil {
		return nil, err
	}
	if out.Data.ResultType != "vector" {
		return nil, fmt.Errorf("prometheus query: unsupported result type %q", out.Data.ResultType)
	}
	var vec []struct {
		Metric map[string]string `json:"metric"`
		Value  []any             `json:"value"`
	}
	if err := json.Unmarshal(out.Data.Result, &vec); err != nil {
		return nil, fmt.Errorf("prometheus query: decode vector: %w", err)
	}
	samples := make([]Sample, 0, len(vec))
	for _, s := range vec {
		f, err := sampleValue(s.Value)
		if err != nil {
			return nil, err
		}
		labels := s.Metric
		if labels == nil {
			labels = map[string]string{}
		}
		samples = append(samples, Sample{Labels: labels, Value: f})
	}
	return samples, nil
}

// Scalar implements API.
func (c *Client) Scalar(ctx context.Context, query string, at time.Time) (float64, bool, error) {
	out, err := c.instant(ctx, query, at)
	if err != nil {
		return 0, false, err
	}
	switch out.Data.ResultType {
	case "scalar":
		var pair []any
		if err := json.Unmarshal(out.Data.Result, &pair); err != nil {
			return 0, false, fmt.Errorf("prometheus query: decode scalar: %w", err)
		}
		f, err := sampleValue(pair)
		return f, err == nil, err
	case "vector":
		var vec []struct {
			Value []any `json:"value"`
		}
		if err := json.Unmarshal(out.Data.Result, &vec); err != nil {
			return 0, false, fmt.Errorf("prometheus query: decode vector: %w", err)
		}
		switch len(vec) {
		case 0:
			return 0, false, nil
		case 1:
			f, err := sampleValue(vec[0].Value)
			return f, err == nil, err
		default:
			return 0, false, fmt.Errorf("prometheus query: expected one sample, got %d", len(vec))
		}
	default:
		return 0, false, fmt.Errorf("prometheus query: unsupported result type %q", out.Data.ResultType)
	}
}

// sampleValue extracts the value of a [timestamp, "value"] pair.
func sampleValue(pair []any) (float64, error) {
	if len(pair) != 2 {
		return 0, fmt.Errorf("prometheus query: malformed sample")
	}
	s, ok := pair[1].(string)
	if !ok {
		return 0, fmt.Errorf("prometheus query: malformed sample value")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("prometheus query: parse value: %w", err)
	}
	return f, nil
}
