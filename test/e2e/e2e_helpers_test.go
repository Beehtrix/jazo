// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"jazo.ai/platform/internal/installer"
	"jazo.ai/platform/internal/litellm"
)

// runOut executes a command with a deadline and returns its combined output.
// Unlike run it does not stream the output: the caller logs it, after
// redacting any secret it carries (e.g. the key printed by `jazo key create`).
// The command is also killed when parent is done.
func runOut(parent context.Context, deadline time.Duration, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 10 * time.Second
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if parent.Err() != nil {
		return buf.String(), fmt.Errorf("%s: %w: %v", name, parent.Err(), err)
	}
	if ctx.Err() != nil {
		return buf.String(), fmt.Errorf("%s: délai de %s dépassé: %w", name, deadline, err)
	}
	return buf.String(), err
}

// logOutput logs out line by line, prefixed, with every secret replaced by ***.
func logOutput(t *testing.T, prefix, out string, secrets ...string) {
	t.Helper()
	out = redact(out, secrets...)
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		t.Logf("%s%s", prefix, l)
	}
}

// virtualKeyRE matches LiteLLM virtual keys and master keys ("sk-...").
var virtualKeyRE = regexp.MustCompile(`sk-[A-Za-z0-9_\-]{6,}`)

// Other secrets shaped by the platform: the token of the MCP server
// jazo-platform (internal/secrets, "jzmcp-" + hex), JWTs (Open WebUI
// sessions, Keycloak tokens), the session cookies of Open WebUI and Keycloak,
// and bearer credentials.
var (
	mcpTokenRE = regexp.MustCompile(`jzmcp-[A-Za-z0-9_\-]+`)
	// The audit ingest token (internal/secrets, "jzaud-" + hex).
	auditTokenRE = regexp.MustCompile(`jzaud-[A-Za-z0-9_\-]+`)
	jwtRE        = regexp.MustCompile(`eyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]*`)
	cookieRE     = regexp.MustCompile(`(?i)\b(token|oauth_session_id|oauth_id_token|oui-session|KEYCLOAK_IDENTITY[A-Z_]*|KEYCLOAK_SESSION[A-Z_]*|AUTH_SESSION_ID[A-Z_]*|KC_RESTART)=[^;\s"']+`)
	// 16 characters at least: the AUTH column of `jazo chat tool list`
	// ("bearer  défini") is not a credential.
	bearerRE = regexp.MustCompile(`(?i)\b(Bearer)\s+[A-Za-z0-9._~+/\-]{16,}=*`)
	// The authorization code, the Keycloak session code, the state and the
	// Keycloak session id (session_state) of an OIDC round trip, listed by
	// the call log of a failed waitForURL (Playwright, c10).
	oidcParamRE = regexp.MustCompile(`\b(code|session_code|session_state|state)=[^&\s"']+`)
)

// redact replaces the given secrets, and anything shaped like a LiteLLM key,
// an MCP token, an audit token, a JWT, a session cookie, a bearer credential
// or an OIDC code or state, by ***.
func redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	s = virtualKeyRE.ReplaceAllString(s, "sk-***")
	s = mcpTokenRE.ReplaceAllString(s, "jzmcp-***")
	s = auditTokenRE.ReplaceAllString(s, "jzaud-***")
	s = jwtRE.ReplaceAllString(s, "eyJ***")
	s = cookieRE.ReplaceAllString(s, "$1=***")
	s = oidcParamRE.ReplaceAllString(s, "$1=***")
	return bearerRE.ReplaceAllString(s, "$1 ***")
}

// kubectl runs kubectl against kubeconfig with a one-minute deadline and
// returns its trimmed combined output.
func kubectl(ctx context.Context, kubeconfig string, args ...string) (string, error) {
	out, err := runOut(ctx, time.Minute, "", "kubectl", append([]string{"--kubeconfig", kubeconfig}, args...)...)
	return strings.TrimSpace(out), err
}

// issuedKey extracts the key printed by `jazo key create`: the line just
// before « Conservez cette clé : … » (internal/cli/key.go, newKeyCreateCmd).
func issuedKey(out string) (string, error) {
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "Conservez cette clé") {
			if i == 0 {
				break
			}
			if k := strings.TrimSpace(lines[i-1]); k != "" {
				return k, nil
			}
			break
		}
	}
	return "", errors.New("no key line before « Conservez cette clé » in the output of jazo key create")
}

// tableHasRow reports whether a table printed by the CLI (newTable in
// internal/cli) has a row whose first column is name.
func tableHasRow(out, name string) bool {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == name {
			return true
		}
	}
	return false
}

// cellSepRE separates the cells of a CLI table (tabwriter, padding 2): cells
// may contain single spaces (« Locataire par défaut », « non (raison) »).
var cellSepRE = regexp.MustCompile(`\s{2,}`)

// tableCell returns the cell of column header in the row whose first cell is
// name, and whether both were found.
func tableCell(out, name, header string) (string, bool) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 {
		return "", false
	}
	col := slices.Index(cellSepRE.Split(strings.TrimSpace(lines[0]), -1), header)
	if col < 0 {
		return "", false
	}
	for _, l := range lines[1:] {
		cells := cellSepRE.Split(strings.TrimSpace(l), -1)
		if len(cells) > col && cells[0] == name {
			return cells[col], true
		}
	}
	return "", false
}

// chatResult is the outcome of one chat completion call.
type chatResult struct {
	Status int
	Body   string // redacted of the key used
	Reply  string
	Tokens int    // usage.total_tokens of a 200 answer
	ID     string // id of a 200 answer: the request_id of the LiteLLM spend log
}

func (r chatResult) String() string {
	body := r.Body
	if len(body) > 300 {
		body = body[:300] + "…"
	}
	return fmt.Sprintf("status %d: %s", r.Status, strings.TrimSpace(body))
}

// chat sends one chat completion with key to the gateway at baseURL. A
// transport failure is an error; any HTTP answer is a result.
func chat(ctx context.Context, hc *http.Client, baseURL, key, model string, maxTokens int) (chatResult, error) {
	return chatWith(ctx, hc, baseURL, key, model, maxTokens, nil)
}

// defaultPrompt is the user message of chat and chatWith.
const defaultPrompt = "Raconte une courte histoire sur un chat."

// chatWith is chat with extra request headers (e.g. x-litellm-customer-id).
func chatWith(ctx context.Context, hc *http.Client, baseURL, key, model string, maxTokens int, headers map[string]string) (chatResult, error) {
	return chatPrompt(ctx, hc, baseURL, key, model, defaultPrompt, maxTokens, headers)
}

// chatPrompt is chatWith with the user message prompt.
func chatPrompt(ctx context.Context, hc *http.Client, baseURL, key, model, prompt string, maxTokens int, headers map[string]string) (chatResult, error) {
	payload, err := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens": maxTokens,
	})
	if err != nil {
		return chatResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return chatResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return chatResult{}, fmt.Errorf("POST /v1/chat/completions: %s", redact(err.Error(), key))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return chatResult{}, fmt.Errorf("POST /v1/chat/completions: read body: %w", err)
	}
	res := chatResult{Status: resp.StatusCode, Body: redact(string(raw), key)}
	if resp.StatusCode != http.StatusOK {
		return res, nil
	}
	var out struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return res, fmt.Errorf("decode chat answer: %w", err)
	}
	if len(out.Choices) > 0 {
		res.Reply = out.Choices[0].Message.Content
	}
	res.Tokens = out.Usage.TotalTokens
	res.ID = out.ID
	return res, nil
}

// embedResult is the answer of one /v1/embeddings call.
type embedResult struct {
	Status int
	Body   string // redacted
	// Dim is the length of the first vector of a 200 answer, 0 if it holds
	// no vector or a value that is not a number.
	Dim int
}

func (r embedResult) String() string { return chatResult{Status: r.Status, Body: r.Body}.String() }

// embed sends one embedding request for input with key to the gateway at
// baseURL. A transport failure is an error; any HTTP answer is a result.
func embed(ctx context.Context, hc *http.Client, baseURL, key, model, input string) (embedResult, error) {
	payload, err := json.Marshal(map[string]any{"model": model, "input": input})
	if err != nil {
		return embedResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/embeddings", bytes.NewReader(payload))
	if err != nil {
		return embedResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return embedResult{}, fmt.Errorf("POST /v1/embeddings: %s", redact(err.Error(), key))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return embedResult{}, fmt.Errorf("POST /v1/embeddings: read body: %w", err)
	}
	res := embedResult{Status: resp.StatusCode, Body: redact(string(raw), key)}
	if resp.StatusCode != http.StatusOK {
		return res, nil
	}
	res.Dim, err = embeddingDim(raw)
	return res, err
}

// embeddingDim returns the length of the first vector of an OpenAI
// embeddings answer, 0 when there is none.
func embeddingDim(raw []byte) (int, error) {
	var out struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, fmt.Errorf("decode embeddings answer: %w", err)
	}
	if len(out.Data) == 0 {
		return 0, nil
	}
	return len(out.Data[0].Embedding), nil
}

// poll calls check every interval until it reports done, timeout elapses or
// ctx is done.
// check returns whether the condition holds and a description of the last
// observation, used in the failure message. It returns the last observation
// and whether the condition was met.
func poll(ctx context.Context, timeout, interval time.Duration, check func() (bool, string)) (bool, string) {
	deadline := time.Now().Add(timeout)
	for {
		ok, last := check()
		if ok {
			return true, last
		}
		if time.Now().Add(interval).After(deadline) {
			return false, last
		}
		select {
		case <-ctx.Done():
			return false, fmt.Sprintf("%s (%v)", last, ctx.Err())
		case <-time.After(interval):
		}
	}
}

// firstCallResult is what watchFirstCall delivers: how long after start a
// first call succeeded, or the last error when the watch ended before any did.
type firstCallResult struct {
	after time.Duration
	err   error
}

// watchFirstCall calls try every interval until it succeeds or ctx is done,
// then delivers one result. It measures criterion C1 while `jazo install` is
// still running.
func watchFirstCall(ctx context.Context, start time.Time, interval time.Duration, try func(context.Context) error) <-chan firstCallResult {
	out := make(chan firstCallResult, 1)
	go func() {
		var last error
		for {
			err := try(ctx)
			if err == nil {
				out <- firstCallResult{after: time.Since(start)}
				return
			}
			// A try cut by the end of the watch does not hide the last real error.
			if last == nil || ctx.Err() == nil {
				last = err
			}
			select {
			case <-ctx.Done():
				out <- firstCallResult{after: time.Since(start), err: fmt.Errorf("no call succeeded: %w", last)}
				return
			case <-time.After(interval):
			}
		}
	}()
	return out
}

// firstModelCall returns the try of watchFirstCall for criterion C1: one
// chat completion through the gateway with the admin key. It fails until
// `jazo install` has written admin.key in dir (the state directory), which
// it does once LiteLLM accepts the key; the state file itself comes later,
// hence apiURL read from the configuration.
func firstModelCall(apiURL, dir string) func(context.Context) error {
	return func(ctx context.Context) error {
		key, err := os.ReadFile(filepath.Join(dir, "admin.key"))
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(key)) == 0 {
			return errors.New("admin.key is empty")
		}
		caPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
		if err != nil {
			return err
		}
		hc, err := installer.HTTPClientWithCA(caPEM)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		lc := &litellm.Client{BaseURL: apiURL, Key: strings.TrimSpace(string(key)), HTTP: hc}
		reply, err := lc.Chat(ctx, "chat-default", "Réponds par un seul mot : bonjour")
		if err != nil {
			return err
		}
		if strings.TrimSpace(reply) == "" {
			return errors.New("chat completion returned an empty reply")
		}
		return nil
	}
}

// statusTenants returns the « Locataires » section of `jazo status`
// (internal/cli/status.go, printProduct), up to « Modèles déployés ».
func statusTenants(out string) string {
	_, rest, ok := strings.Cut(out, "\nLocataires\n")
	if !ok {
		return "(no « Locataires » section)"
	}
	rest, _, _ = strings.Cut(rest, "\nModèles déployés")
	return strings.TrimSpace(rest)
}

// is4xx reports whether status is a client error.
func is4xx(status int) bool { return status >= 400 && status < 500 }
