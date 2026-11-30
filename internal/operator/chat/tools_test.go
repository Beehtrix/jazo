// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package chat_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"jazo.ai/platform/internal/chattools"
	"jazo.ai/platform/internal/operator"
	"jazo.ai/platform/internal/operator/chat"
	"jazo.ai/platform/internal/operator/platformmcp"
	"jazo.ai/platform/internal/operator/testutil"
)

const (
	operatorToken = "jzmcp-operator-token"
	gitlabToken   = "glpat-gitlab-token"
)

// withMCP starts the MCP server of the manager on a free loopback port.
func withMCP(t *testing.T) (testutil.Option, string) {
	addr := testutil.FreeAddr(t)
	return func(o *operator.Options) { o.MCPToken, o.MCPAddr = operatorToken, addr }, addr
}

func toolServersConfigMap(t *testing.T, servers ...chattools.Server) *corev1.ConfigMap {
	t.Helper()
	data, err := chattools.Marshal(servers)
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: chat.Namespace, Name: chattools.ConfigMap},
		Data:       map[string]string{chattools.ConfigMapKey: data},
	}
}

type toolEntry struct {
	Type     string `json:"type"`
	URL      string `json:"url"`
	AuthType string `json:"auth_type"`
	Key      string `json:"key"`
	Config   struct {
		Enable       bool             `json:"enable"`
		AccessGrants []map[string]any `json:"access_grants"`
	} `json:"config"`
	Info struct {
		ID string `json:"id"`
	} `json:"info"`
}

func tools(s *corev1.Secret) []toolEntry {
	var out []toolEntry
	if json.Unmarshal(s.Data[chattools.EnvConnections], &out) != nil {
		return nil
	}
	return out
}

func TestChatToolServersEmptyByDefault(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	s := waitConnection(t, env, func(*corev1.Secret, config) bool { return true })
	if got := string(s.Data[chattools.EnvConnections]); got != "[]" {
		t.Errorf("TOOL_SERVER_CONNECTIONS %q, want []", got)
	}
}

func TestChatToolServersRenderedWithTokensAndRolled(t *testing.T) {
	opt, _ := withMCP(t)
	env := testutil.Start(t, opt)
	namespace(t, env, chat.Namespace)
	openWebUI(t, env)
	create(t, env.Client, toolServersConfigMap(t, chattools.Platform()))
	first := waitStamped(t, env, func(s *corev1.Secret) bool { return len(tools(s)) == 1 })

	s, err := connections(env.Client)
	if err != nil {
		t.Fatal(err)
	}
	p := tools(s)[0]
	if p.Type != "mcp" || p.URL != chattools.PlatformURL || p.AuthType != "bearer" || p.Key != operatorToken ||
		!p.Config.Enable || len(p.Config.AccessGrants) != 0 || p.Info.ID != chattools.PlatformName {
		t.Errorf("jazo-platform entry %+v", p)
	}

	// The CLI order: token, then declaration. One more rollout.
	create(t, env.Client, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: chat.Namespace, Name: chattools.TokensSecret},
		Data:       map[string][]byte{"gitlab": []byte(gitlabToken)},
	})
	var cm corev1.ConfigMap
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chattools.ConfigMap}, &cm); err != nil {
		t.Fatal(err)
	}
	cm.Data = toolServersConfigMap(t, chattools.Platform(),
		chattools.Server{Name: "gitlab", URL: "https://gitlab.example.org/api/v4/mcp", Auth: chattools.AuthBearer, Groups: []string{chattools.AllUsers}}).Data
	if err := env.Client.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}
	second := waitStamped(t, env, func(s *corev1.Secret) bool { return len(tools(s)) == 2 })
	if second == first {
		t.Fatal("hash unchanged after a new tool server")
	}
	s, _ = connections(env.Client)
	g := tools(s)[0]
	if g.Info.ID != "gitlab" || g.Key != gitlabToken || len(g.Config.AccessGrants) != 1 || g.Config.AccessGrants[0]["principal_id"] != "*" {
		t.Errorf("gitlab entry %+v", g)
	}
	for _, e := range events(t, env.Client) {
		if strings.Contains(e.Note, gitlabToken) || strings.Contains(e.Note, operatorToken) {
			t.Errorf("event %s carries a token", e.Reason)
		}
	}

	// A token change alone rolls Open WebUI too.
	var tok corev1.Secret
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: chat.Namespace, Name: chattools.TokensSecret}, &tok); err != nil {
		t.Fatal(err)
	}
	tok.Data["gitlab"] = []byte("glpat-rotated")
	if err := env.Client.Update(ctx, &tok); err != nil {
		t.Fatal(err)
	}
	third := waitStamped(t, env, func(s *corev1.Secret) bool { return len(tools(s)) == 2 && tools(s)[0].Key == "glpat-rotated" })
	if third == second {
		t.Fatal("hash unchanged after a token rotation")
	}
	// No loop.
	gen := deployment(t, env.Client).Generation
	time.Sleep(2 * time.Second)
	if d := deployment(t, env.Client); d.Generation != gen {
		t.Errorf("Deployment generation %d -> %d without a change", gen, d.Generation)
	}
}

func TestChatPlatformToolDisabledWithoutOperatorToken(t *testing.T) {
	env := testutil.Start(t)
	namespace(t, env, chat.Namespace)
	create(t, env.Client, toolServersConfigMap(t, chattools.Platform()))
	s := waitConnection(t, env, func(s *corev1.Secret, _ config) bool { return len(tools(s)) == 1 })
	if p := tools(s)[0]; p.Config.Enable || p.Key != "" {
		t.Errorf("jazo-platform %+v, want disabled without the operator token", p)
	}
}

type bearerTransport string

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// The manager serves jazo-platform from its cache.
func TestPlatformMCPServedByTheManager(t *testing.T) {
	opt, addr := withMCP(t)
	env := testutil.Start(t, opt)
	create(t, env.Client, chatTenant("chat", "qwen"))

	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	var names []string
	testutil.Eventually(t, timeout, func() bool {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cs, err := c.Connect(cctx, &mcp.StreamableClientTransport{
			Endpoint: "http://" + addr + platformmcp.Path, MaxRetries: -1, DisableStandaloneSSE: true,
			HTTPClient: &http.Client{Transport: bearerTransport(operatorToken)},
		}, nil)
		if err != nil {
			return false
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.CallTool(cctx, &mcp.CallToolParams{Name: platformmcp.ToolTenants})
		if err != nil || res.IsError {
			return false
		}
		b, _ := json.Marshal(res.StructuredContent)
		var out platformmcp.Tenants
		if json.Unmarshal(b, &out) != nil {
			return false
		}
		names = nil
		for _, tn := range out.Tenants {
			names = append(names, tn.Name)
		}
		return len(names) == 1 && names[0] == "chat"
	})
	resp, err := http.Post("http://"+addr+platformmcp.Path, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without token: status %d, want 401", resp.StatusCode)
	}
}
