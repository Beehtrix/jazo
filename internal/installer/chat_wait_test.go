// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package installer

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"jazo.ai/platform/internal/operator/chat"
)

// The key of the Tenant chat reaches Open WebUI after step 9 applied the
// Tenant: the operator issues it, writes it to the connection Secret and
// rolls the Deployment, whose strategy is Recreate. Until the new pod is
// ready the chat answers 503 (3 min 49 s after « Installation terminée » on
// the acceptance of November 2026), so jazo install waits for it.

const fakeChatKey = "sk-chat"

// fakeChatData is the connection Secret the operator writes, with key ("" =
// the key of the Tenant chat is not exported yet).
func fakeChatData(key string) map[string][]byte {
	return map[string][]byte{
		chat.EnvBaseURLs: []byte("http://litellm.jazo-gateway.svc:4000/v1"),
		chat.EnvKeys:     []byte(key),
		chat.EnvConfigs:  []byte(`{"0":{"enable":true}}`),
		chat.EnvRAGKey:   []byte(key),
	}
}

func fakeChatSecret(key string) *unstructured.Unstructured {
	data := map[string]any{}
	for k, v := range fakeChatData(key) {
		data[k] = base64.StdEncoding.EncodeToString(v)
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"namespace": chat.Namespace, "name": chat.ConnectionsSecret},
		"data":     data,
	}}
}

// fakeChatDeployment is the Open WebUI Deployment stamped with the hash of
// the connection holding key, with available pods out of one wanted.
func fakeChatDeployment(key string, generation, observed, updated, total, available int64) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"namespace": chat.Namespace, "name": chat.Deployment, "generation": generation},
		"spec": map[string]any{
			"replicas": int64(1),
			"template": map[string]any{"metadata": map[string]any{
				"annotations": map[string]any{chat.HashAnnotation: chat.Hash(fakeChatData(key))},
			}},
		},
		"status": map[string]any{
			"observedGeneration": observed, "updatedReplicas": updated, "replicas": total, "availableReplicas": available,
		},
	}}
}

func TestChatConnection(t *testing.T) {
	rolled := fakeChatDeployment(fakeChatKey, 3, 3, 1, 1, 1)
	cases := map[string]struct {
		secret, deployment *unstructured.Unstructured
		// want is a fragment of what is still missing; "" = the chat is in service.
		want string
	}{
		"in service":                       {fakeChatSecret(fakeChatKey), rolled, ""},
		"no secret yet":                    {nil, rolled, "Secret jazo-chat/openwebui-connections pas encore écrit"},
		"key not exported":                 {fakeChatSecret(""), fakeChatDeployment("", 2, 2, 1, 1, 1), "clé du locataire chat pas encore exportée"},
		"no deployment":                    {fakeChatSecret(fakeChatKey), nil, "Deployment jazo-chat/open-webui absent"},
		"deployment on the keyless hash":   {fakeChatSecret(fakeChatKey), fakeChatDeployment("", 2, 2, 1, 1, 1), "pas encore redéployé avec la clé"},
		"stamp not observed":               {fakeChatSecret(fakeChatKey), fakeChatDeployment(fakeChatKey, 3, 2, 1, 1, 1), "redéploiement d'Open WebUI en cours"},
		"old pod stopping (Recreate)":      {fakeChatSecret(fakeChatKey), fakeChatDeployment(fakeChatKey, 3, 3, 0, 1, 0), "redéploiement d'Open WebUI en cours"},
		"new pod starting":                 {fakeChatSecret(fakeChatKey), fakeChatDeployment(fakeChatKey, 3, 3, 1, 1, 0), "0/1 pod prêt"},
		"old and new pods (RollingUpdate)": {fakeChatSecret(fakeChatKey), fakeChatDeployment(fakeChatKey, 3, 3, 1, 2, 2), "redéploiement d'Open WebUI en cours"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := chatConnection(c.secret, c.deployment)
			if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Errorf("chatConnection = %q, want %q", got, c.want)
			}
			if strings.Contains(got, fakeChatKey) {
				t.Errorf("chatConnection names the key: %q", got)
			}
		})
	}
}

func chatReads(calls []string) (secret, deployment int) {
	for _, c := range calls {
		switch c {
		case "kube.Get Secret/jazo-chat/openwebui-connections":
			secret++
		case "kube.Get Deployment/jazo-chat/open-webui":
			deployment++
		}
	}
	return secret, deployment
}

func TestRun_waitsForTheChat(t *testing.T) {
	h := newHarness(t)
	h.kube.chatKeyMisses, h.kube.chatRollMisses = 2, 3
	if _, err := h.inst.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.out)
	}
	// Two reads without the key, three while Open WebUI restarts, one in service.
	if s, d := chatReads(h.rec.calls); s != 6 || d != 4 {
		t.Errorf("reads of the connection: Secret %d, Deployment %d; want 6 and 4\n%s", s, d, strings.Join(h.rec.calls, "\n"))
	}
	if last := h.rec.calls[len(h.rec.calls)-1]; last != "kube.Get Deployment/jazo-chat/open-webui" {
		t.Errorf("last call %q: the wait for the chat ends step 9", last)
	}
	out := h.out.String()
	if !strings.Contains(out, "Interface de chat : Open WebUI en service avec la clé du locataire chat") {
		t.Errorf("output lacks the chat line:\n%s", out)
	}
	if strings.Contains(out, "⚠") || strings.Contains(out, fakeChatKey) {
		t.Errorf("unexpected warning, or key printed:\n%s", out)
	}
}

func TestRun_chatNotBackIsAWarning(t *testing.T) {
	for name, set := range map[string]func(*fakeKube){
		"key never exported": func(f *fakeKube) { f.chatKeyMisses = 1 << 30 },
		"pod never ready":    func(f *fakeKube) { f.chatRollMisses = 1 << 30 },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.inst.Deps.KeyWait = KeyWait{Interval: time.Millisecond, ChatTimeout: 30 * time.Millisecond}
			set(h.kube)
			st, err := h.inst.Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v (the platform is usable without the chat)\n%s", err, h.out)
			}
			if st == nil {
				t.Fatal("no state returned")
			}
			out := h.out.String()
			for _, want := range []string{"⚠ interface de chat pas encore disponible après 30ms", "jazo verify", "Installation terminée"} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "Open WebUI en service") || strings.Contains(out, fakeChatKey) {
				t.Errorf("chat announced in service, or key printed:\n%s", out)
			}
		})
	}
}

func TestRun_chatWaitStopsWithTheContext(t *testing.T) {
	h := newHarness(t)
	h.kube.chatKeyMisses = 1 << 30
	ctx, cancel := context.WithCancel(context.Background())
	h.kube.onChatRead = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	if _, err := h.inst.Run(ctx); err == nil {
		t.Fatalf("Run succeeded after its context ended\n%s", h.out)
	}
}

func TestUpgrade_waitsForTheChat(t *testing.T) {
	h := installed(t)
	h.kube.chatRollMisses = 2
	if err := h.inst.Upgrade(context.Background()); err != nil {
		t.Fatalf("Upgrade: %v\n%s", err, h.out)
	}
	if s, d := chatReads(h.rec.calls); s != 3 || d != 3 {
		t.Errorf("reads of the connection: Secret %d, Deployment %d; want 3 and 3", s, d)
	}
	if !strings.Contains(h.out.String(), "Interface de chat : Open WebUI en service") {
		t.Errorf("output lacks the chat line:\n%s", h.out)
	}
}

// The names and the hash of the chat connection are repeated in the
// installer, like the other names shared with the operator.
func TestChatNames_matchOperator(t *testing.T) {
	for name, pair := range map[string][2]string{
		"namespace":  {chatNamespace, chat.Namespace},
		"secret":     {chatConnectionsSecret, chat.ConnectionsSecret},
		"deployment": {chatDeployment, chat.Deployment},
		"annotation": {chatHashAnnotation, chat.HashAnnotation},
		"key":        {chatKeysEnv, chat.EnvKeys},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: %q, operator %q", name, pair[0], pair[1])
		}
	}
	for _, data := range []map[string][]byte{nil, {}, fakeChatData(""), fakeChatData(fakeChatKey), {"b": []byte("1"), "a": nil, "ab": []byte("=")}} {
		if got, want := connectionsHash(data), chat.Hash(data); got != want {
			t.Errorf("connectionsHash(%d keys) = %s, operator %s", len(data), got, want)
		}
	}
}
