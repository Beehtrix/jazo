// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package keycloak is a minimal Keycloak admin client for the tenant groups.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// tokenMargin is how long before expiry the admin token is renewed.
const tokenMargin = 30 * time.Second

// AdminAPI is the group administration surface used by the operator.
type AdminAPI interface {
	// EnsureGroup creates the group at path ("tenants/<name>") and its parents, and returns the id of the last segment.
	EnsureGroup(ctx context.Context, path string) (string, error)
	// DeleteGroup removes the group at path; a missing group is not an error.
	DeleteGroup(ctx context.Context, path string) error
	GroupExists(ctx context.Context, path string) (bool, error)
}

// Client talks to the admin API of a Keycloak realm.
type Client struct {
	baseURL, realm, user, password string
	http                           *http.Client
	now                            func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

var _ AdminAPI = (*Client)(nil)

// NewClient returns a client that authenticates as the master-realm admin user
// (password grant, client admin-cli) and administers the given realm.
func NewClient(baseURL, realm, adminUser, adminPassword string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), realm: realm, user: adminUser, password: adminPassword,
		http: &http.Client{Timeout: 30 * time.Second}, now: time.Now,
	}
}

// StatusError is an unexpected answer of Keycloak.
type StatusError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %s", e.Method, e.Path, e.Status, e.Body)
}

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

// bearer returns a valid access token, requesting a new one when fewer than tokenMargin remain.
func (c *Client) bearer(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.expires.Sub(c.now()) > tokenMargin {
		return c.token, nil
	}
	const path = "/realms/master/protocol/openid-connect/token"
	form := url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {c.user}, "password": {c.password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, _, body, err := c.send(req)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", &StatusError{Method: http.MethodPost, Path: path, Status: status, Body: string(body)}
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("token response: invalid (%v)", err)
	}
	c.token = out.AccessToken
	c.expires = c.now().Add(time.Duration(out.ExpiresIn) * time.Second)
	return c.token, nil
}

func (c *Client) send(req *http.Request) (int, http.Header, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: read body: %w", req.Method, req.URL.Path, err)
	}
	return resp.StatusCode, resp.Header, body, nil
}

// admin performs an authenticated request under /admin/realms/{realm}. It requires
// one of the wanted statuses and decodes a JSON body into out when out is not nil.
func (c *Client) admin(ctx context.Context, method, path string, payload, out any, want ...int) (http.Header, error) {
	tok, err := c.bearer(ctx)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	full := "/admin/realms/" + url.PathEscape(c.realm) + path
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+full, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	status, hdr, body, err := c.send(req)
	if err != nil {
		return nil, err
	}
	for _, w := range want {
		if status == w {
			if out != nil {
				if err := json.Unmarshal(body, out); err != nil {
					return nil, fmt.Errorf("%s %s: decode response: %w", method, full, err)
				}
			}
			return hdr, nil
		}
	}
	route, _, _ := strings.Cut(full, "?")
	return nil, &StatusError{Method: method, Path: route, Status: status, Body: string(body)}
}

// groupRep is a Keycloak group. ID is omitted when empty: on creation,
// Keycloak 26 reads any id (even "") as "move this existing group here" and
// answers 404 "Could not find child by id".
type groupRep struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

func splitPath(path string) ([]string, error) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for _, s := range segs {
		if s == "" {
			return nil, fmt.Errorf("invalid group path %q", path)
		}
	}
	return segs, nil
}

// find returns the id of the child called name under parentID ("" for top level), or "" when absent.
func (c *Client) find(ctx context.Context, parentID, name string) (string, error) {
	var groups []groupRep
	var err error
	if parentID == "" {
		_, err = c.admin(ctx, http.MethodGet, "/groups?exact=true&search="+url.QueryEscape(name), nil, &groups, http.StatusOK)
	} else {
		_, err = c.admin(ctx, http.MethodGet, "/groups/"+url.PathEscape(parentID)+"/children?first=0&max=1000", nil, &groups, http.StatusOK)
	}
	if err != nil {
		return "", err
	}
	for _, g := range groups {
		if g.Name == name {
			return g.ID, nil
		}
	}
	return "", nil
}

// resolve walks the path and returns the id of its last segment, or "" when a segment is missing.
func (c *Client) resolve(ctx context.Context, segs []string) (string, error) {
	id := ""
	for _, name := range segs {
		next, err := c.find(ctx, id, name)
		if err != nil || next == "" {
			return "", err
		}
		id = next
	}
	return id, nil
}

// EnsureGroup implements AdminAPI.
func (c *Client) EnsureGroup(ctx context.Context, path string) (string, error) {
	segs, err := splitPath(path)
	if err != nil {
		return "", err
	}
	id := ""
	for _, name := range segs {
		found, err := c.find(ctx, id, name)
		if err != nil {
			return "", err
		}
		if found == "" {
			found, err = c.create(ctx, id, name)
			if err != nil {
				return "", err
			}
		}
		id = found
	}
	return id, nil
}

// create makes a group and returns its id; a concurrent creation (409) is resolved by a lookup.
func (c *Client) create(ctx context.Context, parentID, name string) (string, error) {
	path := "/groups"
	if parentID != "" {
		path = "/groups/" + url.PathEscape(parentID) + "/children"
	}
	hdr, err := c.admin(ctx, http.MethodPost, path, groupRep{Name: name}, nil, http.StatusCreated)
	if err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusConflict {
			if id, ferr := c.find(ctx, parentID, name); ferr == nil && id != "" {
				return id, nil
			}
		}
		return "", err
	}
	loc := hdr.Get("Location")
	id := loc[strings.LastIndex(loc, "/")+1:]
	if id == "" {
		return "", fmt.Errorf("create group %q: no id in Location header", name)
	}
	return id, nil
}

// DeleteGroup implements AdminAPI.
func (c *Client) DeleteGroup(ctx context.Context, path string) error {
	segs, err := splitPath(path)
	if err != nil {
		return err
	}
	id, err := c.resolve(ctx, segs)
	if err != nil || id == "" {
		return err
	}
	_, err = c.admin(ctx, http.MethodDelete, "/groups/"+url.PathEscape(id), nil, nil, http.StatusNoContent)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// GroupExists implements AdminAPI.
func (c *Client) GroupExists(ctx context.Context, path string) (bool, error) {
	segs, err := splitPath(path)
	if err != nil {
		return false, err
	}
	id, err := c.resolve(ctx, segs)
	return id != "", err
}
