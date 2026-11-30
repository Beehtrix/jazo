// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	// jwksTimeout bounds one read of the signing keys: without it a Keycloak
	// that accepts the connection and never answers would block the key set
	// for the life of the process (go-oidc has no timeout of its own).
	jwksTimeout = 5 * time.Second
	// jwksReplay is how long the last successful answer of the key endpoint is
	// replayed without contacting Keycloak. go-oidc re-reads the keys after
	// ANY signature failure, so without this an anonymous caller sending forged
	// RS256 tokens would make jazo-api query Keycloak once per request. The
	// cost: a token of a freshly rotated key may be refused (401) for up to this
	// long.
	jwksReplay = 10 * time.Second
	// maxJWKSBytes caps the key document kept in memory.
	maxJWKSBytes = 1 << 20
)

// replayTransport is the HTTP transport of the key set. It replays the last
// 2xx answer for ttl; failures (transport errors, non-2xx) are never cached.
type replayTransport struct {
	next http.RoundTripper
	ttl  time.Duration
	now  func() time.Time

	mu     sync.Mutex
	at     time.Time
	status int
	header http.Header
	body   []byte
}

func (t *replayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	if t.body != nil && t.now().Sub(t.at) < t.ttl {
		resp := t.replay(req)
		t.mu.Unlock()
		return resp, nil
	}
	t.mu.Unlock()

	resp, err := t.next.RoundTrip(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxJWKSBytes {
		return nil, errors.New("key document too large") // treated as a failed read
	}
	t.mu.Lock()
	t.at, t.status, t.header, t.body = t.now(), resp.StatusCode, resp.Header.Clone(), body
	resp2 := t.replay(req)
	t.mu.Unlock()
	return resp2, nil
}

// replay builds a response from the stored answer; t.mu must be held.
func (t *replayTransport) replay(req *http.Request) *http.Response {
	return &http.Response{
		Status:        http.StatusText(t.status),
		StatusCode:    t.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        t.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(t.body)),
		ContentLength: int64(len(t.body)),
		Request:       req,
	}
}
