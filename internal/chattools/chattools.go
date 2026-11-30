// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package chattools holds the external tool servers (MCP, Streamable HTTP)
// of the chat interface: their declaration in the ConfigMap
// jazo-chat/chat-tool-servers (no secret), their tokens in the Secret
// jazo-chat/chat-tool-tokens, both written by `jazo chat tool`, and their
// rendering into the TOOL_SERVER_CONNECTIONS variable of Open WebUI v0.13.3,
// which the operator writes into the Secret jazo-chat/openwebui-connections
// (the rendered value embeds the bearer tokens: never in a ConfigMap).
// ADR 0008.
package chattools

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	// Namespace is the namespace of Open WebUI.
	Namespace = "jazo-chat"
	// ConfigMap declares the tool servers (key ConfigMapKey, a JSON list of Server).
	ConfigMap = "chat-tool-servers"
	// ConfigMapKey is the key of ConfigMap holding the servers.
	ConfigMapKey = "servers.json"
	// TokensSecret holds the bearer token of each tool server, by server name.
	TokensSecret = "chat-tool-tokens"
	// EnvConnections is the Open WebUI variable of the tool servers.
	EnvConnections = "TOOL_SERVER_CONNECTIONS"

	// PlatformName is the read-only MCP server of the operator.
	PlatformName = "jazo-platform"
	// PlatformURL is its in-cluster endpoint (Service jazo-product/jazo-platform-mcp).
	// The operator's own token is only ever attached to this URL.
	PlatformURL = "http://jazo-platform-mcp.jazo-product.svc:8090/mcp"

	// AdminGroup is the Keycloak group whose members are Open WebUI admins.
	AdminGroup = "platform-admins"
	// AllUsers opens a tool server to every user of the chat.
	AllUsers = "*"
)

// Auth is how Open WebUI authenticates to a tool server.
type Auth string

// The authentication modes of `jazo chat tool add --auth`.
const (
	// AuthNone sends no credentials.
	AuthNone Auth = "none"
	// AuthBearer sends the shared token of TokensSecret.
	AuthBearer Auth = "bearer"
	// AuthSession sends the Open WebUI session token of the user.
	AuthSession Auth = "session"
	// AuthOAuth sends the Keycloak access token of the user (system_oauth).
	AuthOAuth Auth = "oauth"
)

// Auths lists the valid modes.
var Auths = []Auth{AuthNone, AuthBearer, AuthSession, AuthOAuth}

// openWebUIAuth maps a mode to the auth_type of Open WebUI v0.13.3
// (utils/tools.py, build_tool_server_headers).
var openWebUIAuth = map[Auth]string{
	AuthNone:    "none",
	AuthBearer:  "bearer",
	AuthSession: "session",
	AuthOAuth:   "system_oauth",
}

// Server is one tool server of ConfigMap. It never holds a token.
type Server struct {
	// Name identifies the server: Open WebUI tool id server:mcp:<name>, key
	// of its token in TokensSecret.
	Name string `json:"name"`
	// URL is the Streamable HTTP endpoint of the MCP server.
	URL  string `json:"url"`
	Auth Auth   `json:"auth"`
	// Groups who may use the server: empty or [platform-admins] means the
	// Open WebUI admins only, [*] every user. Open WebUI v0.13.3 grants a
	// group by its internal id only, so no other group can be declared.
	Groups      []string `json:"groups,omitempty"`
	Description string   `json:"description,omitempty"`
	// TokenKey is the key of its token in TokensSecret: Name, or
	// Name.<suffix> for a token written by `jazo chat tool add` (a new key
	// per token, so that the declaration switches URL and token at once).
	TokenKey string `json:"tokenKey,omitempty"`
	// AllowExternalSession lets an AuthSession server live outside the
	// cluster (`jazo chat tool add --allow-external-session`): the server
	// then receives the Open WebUI session of each user, admins included.
	AllowExternalSession bool `json:"allowExternalSession,omitempty"`
}

// tokenKey returns the key of the token of s in TokensSecret, "" when
// TokenKey belongs to another server (never read).
func (s Server) tokenKey() string {
	switch {
	case s.TokenKey == "":
		return s.Name
	case s.TokenKey == s.Name || strings.HasPrefix(s.TokenKey, s.Name+"."):
		return s.TokenKey
	}
	return ""
}

// OwnsTokenKey reports whether k is a token key of the server name.
func OwnsTokenKey(name, k string) bool { return k == name || strings.HasPrefix(k, name+".") }

// NewTokenKey returns a fresh token key for the server name.
func NewTokenKey(name string) (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return name + "." + hex.EncodeToString(b), nil
}

// Platform returns the default declaration of the operator's MCP server.
func Platform() Server {
	return Server{
		Name:        PlatformName,
		URL:         PlatformURL,
		Auth:        AuthBearer,
		Groups:      []string{AdminGroup},
		Description: "État de la plateforme JAZO en lecture seule : locataires, modèles déployés, consommation du mois, santé.",
	}
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// MaxNameLength bounds a server name (it prefixes the tool names shown to the model).
const MaxNameLength = 40

// ValidName reports whether name is a valid server name: a DNS label of at
// most MaxNameLength characters.
func ValidName(name string) bool { return len(name) <= MaxNameLength && nameRE.MatchString(name) }

// The reasons CheckURL refuses a URL.
var (
	ErrURLInvalid   = errors.New("not an absolute http or https URL with a host")
	ErrURLUserinfo  = errors.New("URL with credentials")
	ErrURLQuery     = errors.New("URL with a query string or fragment")
	ErrURLLoopback  = errors.New("loopback or unspecified address")
	ErrURLLinkLocal = errors.New("link-local or cloud metadata address")
	ErrURLPlainHTTP = errors.New("credentials over plain http to a host outside the cluster")
	ErrURLPlatform  = errors.New("URL of the operator's MCP server")
	// ErrExternalSession refuses the Open WebUI session of the users to a
	// host outside the cluster unless AllowExternalSession is set.
	ErrExternalSession = errors.New("session auth to a host outside the cluster without allowExternalSession")
)

// metadataHosts are cloud metadata host names (their addresses are link-local).
var metadataHosts = []string{"metadata.google.internal", "metadata"}

// ClusterInternal reports whether host is a Kubernetes service name.
func ClusterInternal(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return strings.HasSuffix(h, ".svc") || strings.HasSuffix(h, ".svc.cluster.local")
}

// PointsAtPlatform reports whether u targets the Service of the operator's MCP server.
func PointsAtPlatform(u string) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(p.Hostname(), "."))
	return h == "jazo-platform-mcp.jazo-product" || h == "jazo-platform-mcp.jazo-product.svc" ||
		h == "jazo-platform-mcp.jazo-product.svc.cluster.local"
}

// CheckURL returns why u cannot be the endpoint of a tool server using
// auth, nil when it can: http or https with a host, no credentials, query
// string or fragment, no loopback, link-local or metadata address, and
// https for a token (bearer, session, oauth) unless the host is a cluster
// service name.
func CheckURL(u string, auth Auth) error {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Hostname() == "" {
		return ErrURLInvalid
	}
	if p.User != nil {
		return ErrURLUserinfo
	}
	if p.RawQuery != "" || p.ForceQuery || p.Fragment != "" || strings.Contains(u, "#") {
		return ErrURLQuery
	}
	h := strings.ToLower(strings.TrimSuffix(p.Hostname(), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return ErrURLLoopback
	}
	if slices.Contains(metadataHosts, h) {
		return ErrURLLinkLocal
	}
	if ip := net.ParseIP(h); ip != nil {
		switch {
		case ip.IsLoopback() || ip.IsUnspecified():
			return ErrURLLoopback
		case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
			return ErrURLLinkLocal
		}
	}
	if p.Scheme == "http" && auth != AuthNone && !ClusterInternal(h) {
		return ErrURLPlainHTTP
	}
	return nil
}

// host returns the lower-case host name of u, "" when u does not parse.
func host(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(p.Hostname(), "."))
}

// CheckSession returns ErrExternalSession when s sends the Open WebUI session
// of the users (AuthSession) to a host that is not a cluster service and
// AllowExternalSession is not set: that session token lets its holder act as
// the user in Open WebUI, admins included (read the chat key and the tool
// tokens, rewrite the connections).
func CheckSession(s Server) error {
	if s.Auth == AuthSession && !ClusterInternal(host(s.URL)) && !s.AllowExternalSession {
		return ErrExternalSession
	}
	return nil
}

// ForwardsUserCredential reports whether s sends a credential of the user
// (session or oauth) to a host outside the cluster.
func ForwardsUserCredential(s Server) bool {
	return (s.Auth == AuthSession || s.Auth == AuthOAuth) && !ClusterInternal(host(s.URL))
}

// ValidAuth reports whether a is a known mode.
func ValidAuth(a Auth) bool { return slices.Contains(Auths, a) }

// UndeclarableGroups returns the groups of g that cannot be declared (any
// other than AdminGroup and AllUsers).
func UndeclarableGroups(g []string) []string {
	var out []string
	for _, x := range g {
		if x != AdminGroup && x != AllUsers {
			out = append(out, x)
		}
	}
	return out
}

// Parse decodes the data of ConfigMap; empty data means no server.
func Parse(data string) ([]Server, error) {
	if strings.TrimSpace(data) == "" {
		return nil, nil
	}
	var s []Server
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		return nil, fmt.Errorf("parse %s/%s %s: %w", Namespace, ConfigMap, ConfigMapKey, err)
	}
	return s, nil
}

// Marshal encodes servers for ConfigMap, sorted by name.
func Marshal(servers []Server) (string, error) {
	s := slices.Clone(servers)
	slices.SortFunc(s, func(a, b Server) int { return strings.Compare(a.Name, b.Name) })
	if s == nil {
		s = []Server{}
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

// connection is one entry of TOOL_SERVER_CONNECTIONS (Open WebUI v0.13.3:
// routers/configs.py ToolServerConnection, utils/tools.py connect_mcp_server,
// utils/access_control has_connection_access). path and key are always
// present: the admin endpoint GET /api/v1/configs/tool_servers requires them.
type connection struct {
	Type     string `json:"type"`
	URL      string `json:"url"`
	Path     string `json:"path"`
	AuthType string `json:"auth_type"`
	Key      string `json:"key"`
	Config   config `json:"config"`
	Info     info   `json:"info"`
}

type config struct {
	Enable bool `json:"enable"`
	// AccessGrants empty: admins only (has_connection_access).
	AccessGrants []grant `json:"access_grants"`
}

type grant struct {
	PrincipalType string `json:"principal_type"`
	PrincipalID   string `json:"principal_id"`
	Permission    string `json:"permission"`
}

type info struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Render returns the value of EnvConnections for servers, with the bearer
// tokens of tokens (by server name) and platformToken for the entry whose
// URL is PlatformURL, and the problems found, one per line, never holding a
// token. A server that cannot be rendered safely is left out (invalid name,
// URL or mode, duplicate, session auth outside the cluster without
// AllowExternalSession) or disabled (bearer without token); undeclarable
// groups fall back to admins only (fail closed).
func Render(servers []Server, tokens map[string][]byte, platformToken string) ([]byte, []string) {
	var problems []string
	out := []connection{}
	seen := map[string]bool{}
	for _, s := range servers {
		switch {
		case !ValidName(s.Name):
			problems = append(problems, fmt.Sprintf("tool server %q: invalid name, left out", s.Name))
			continue
		case seen[s.Name]:
			problems = append(problems, fmt.Sprintf("tool server %s: declared twice, the first one is kept", s.Name))
			continue
		case !ValidAuth(s.Auth):
			problems = append(problems, fmt.Sprintf("tool server %s: unknown auth %q, left out", s.Name, s.Auth))
			continue
		case s.Name == PlatformName && s.URL != PlatformURL:
			problems = append(problems, fmt.Sprintf("tool server %s: URL other than %s, left out", s.Name, PlatformURL))
			continue
		case s.Name != PlatformName && PointsAtPlatform(s.URL):
			problems = append(problems, fmt.Sprintf("tool server %s: %v reserved to %s, left out", s.Name, ErrURLPlatform, PlatformName))
			continue
		}
		if err := CheckURL(s.URL, s.Auth); err != nil {
			problems = append(problems, fmt.Sprintf("tool server %s: %v, left out", s.Name, err))
			continue
		}
		if err := CheckSession(s); err != nil {
			problems = append(problems, fmt.Sprintf("tool server %s: %v, left out", s.Name, err))
			continue
		}
		seen[s.Name] = true
		c := connection{
			Type:     "mcp",
			URL:      s.URL,
			AuthType: openWebUIAuth[s.Auth],
			Config:   config{Enable: true, AccessGrants: []grant{}},
			Info:     info{ID: s.Name, Name: s.Name, Description: s.Description},
		}
		platform := s.Name == PlatformName
		if s.Auth == AuthBearer {
			if platform {
				c.Key = platformToken
			} else if k := s.tokenKey(); k != "" {
				c.Key = string(tokens[k])
			}
			if c.Key == "" {
				c.Config.Enable = false
				problems = append(problems, fmt.Sprintf("tool server %s: no bearer token, disabled", s.Name))
			}
		}
		switch {
		case platform:
			// Always the admins (platform-admins), whatever is declared.
			if slices.ContainsFunc(s.Groups, func(g string) bool { return g != AdminGroup }) {
				problems = append(problems, fmt.Sprintf("tool server %s: groups %s ignored, restricted to the admins", s.Name, strings.Join(s.Groups, ",")))
			}
		case slices.Contains(s.Groups, AllUsers):
			c.Config.AccessGrants = []grant{{PrincipalType: "user", PrincipalID: "*", Permission: "read"}}
		}
		if bad := UndeclarableGroups(s.Groups); !platform && len(bad) > 0 && !slices.Contains(s.Groups, AllUsers) {
			problems = append(problems, fmt.Sprintf("tool server %s: groups %s cannot be declared, restricted to the admins", s.Name, strings.Join(bad, ",")))
		}
		out = append(out, c)
	}
	b, _ := json.Marshal(out) //nolint:errchkjson // plain structs always marshal
	return b, problems
}
