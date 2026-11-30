// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/kube"
)

// erasure is one call to Erase.
type erasure struct {
	tenant   string
	from, to time.Time
}

// fakeJournal simulates the journal reached through the port-forward.
type fakeJournal struct {
	entries []audit.Entry
	queries []audit.Filter
	erased  []erasure
	// erasureList is what Erasures answers; listErr, when set, is returned.
	erasureList []audit.Erasure
	listErr     error
	// calls is the order of the calls to Erase and Flush ("erase", "flush").
	calls []string
	// eraseErr and flushErr, when set, are returned by Erase and Flush.
	eraseErr, flushErr error
	// opened counts the connections, kubeconfig is that of the last one.
	opened, stopped int
	kubeconfig      string
}

func (j *fakeJournal) Query(_ context.Context, f audit.Filter) ([]audit.Entry, error) {
	j.queries = append(j.queries, f)
	return j.entries, nil
}

func (j *fakeJournal) Erase(_ context.Context, tenant string, from, to time.Time) error {
	j.calls = append(j.calls, "erase")
	if j.eraseErr != nil {
		return j.eraseErr
	}
	j.erased = append(j.erased, erasure{tenant, from, to})
	return nil
}

func (j *fakeJournal) Erasures(_ context.Context) ([]audit.Erasure, error) {
	j.calls = append(j.calls, "erasures")
	return j.erasureList, j.listErr
}

func (j *fakeJournal) Flush(_ context.Context) error {
	j.calls = append(j.calls, "flush")
	return j.flushErr
}

// flushes counts the calls to Flush.
func (j *fakeJournal) flushes() int {
	n := 0
	for _, c := range j.calls {
		if c == "flush" {
			n++
		}
	}
	return n
}

// newJournal installs a simulated journal behind openAuditJournal, with the
// clusters of newHarness.
func newJournal(t *testing.T, entries ...audit.Entry) (*harness, *fakeJournal) {
	t.Helper()
	h := newHarness(t)
	j := &fakeJournal{entries: entries}
	prev := openAuditJournal
	openAuditJournal = func(_ context.Context, kubeconfig string, _ io.Writer) (auditJournal, func(), error) {
		j.opened++
		j.kubeconfig = kubeconfig
		return j, func() { j.stopped++ }, nil
	}
	t.Cleanup(func() { openAuditJournal = prev })
	return h, j
}

var (
	entryA = audit.Entry{Time: time.Date(2026, 11, 12, 10, 0, 1, 500_000_000, time.UTC), ID: "c2", Tenant: "equipe-a", Key: "app",
		Model: "chat-default", ServedModel: "qwen", Backend: "llamacpp", CallType: "acompletion", PromptTokens: 12, CompletionTokens: 7,
		LatencyMS: 1235, Status: "success", EndUser: "alice@exemple.fr"}
	entryP = audit.Entry{Time: time.Date(2026, 11, 12, 9, 59, 0, 0, time.UTC), ID: "c1", Tenant: audit.PlatformTenant,
		Model: "inconnu", CallType: "acompletion", LatencyMS: 3, Status: "failure", ErrorCode: "401", ErrorClass: "AuthenticationError"}
)

func TestAudit_table(t *testing.T) {
	h, j := newJournal(t, entryA, entryP)
	row := func(a, b, c, d, e, f, g, h string) string {
		return strings.TrimRight(strings.Join([]string{pad(a, 22), pad(b, 11), pad(c, 5), pad(d, 14), pad(e, 8), pad(f, 9), pad(g, 11), h}, ""), " ") + "\n"
	}
	want := row("HORODATAGE", "LOCATAIRE", "CLÉ", "MODÈLE", "JETONS", "LATENCE", "STATUT", "UTILISATEUR") +
		row("2026-11-12T10:00:01Z", "equipe-a", "app", "chat-default", "12/7", "1235 ms", "succès", "alice@exemple.fr") +
		row("2026-11-12T09:59:00Z", "_platform", "-", "inconnu", "0/0", "3 ms", "échec 401", "-")
	if out := h.ok("audit"); out != want {
		t.Errorf("stdout =\n%s\nwant\n%s", out, want)
	}
	if j.opened != 1 || j.stopped != 1 {
		t.Errorf("journal opened %d, stopped %d; want 1 and 1", j.opened, j.stopped)
	}
}

// pad left-aligns s on n runes.
func pad(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-len([]rune(s))))
}

func TestAudit_jsonWritesTheEntries(t *testing.T) {
	h, _ := newJournal(t, entryA, entryP)
	out := h.ok("audit", "-o", "json")
	var got []audit.Entry
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not a JSON array of entries: %v\n%s", err, out)
	}
	if len(got) != 2 || got[0] != entryA || got[1] != entryP {
		t.Errorf("entries = %+v", got)
	}
}

func TestAudit_empty(t *testing.T) {
	h, _ := newJournal(t)
	if out := h.ok("audit"); out != "Aucune entrée sur la période.\n" {
		t.Errorf("table: stdout = %q", out)
	}
	if out := h.ok("audit", "-o", "json"); out != "[]\n" {
		t.Errorf("json: stdout = %q", out)
	}
}

func TestAudit_filterFromFlags(t *testing.T) {
	h, j := newJournal(t)
	h.ok("audit", "--tenant", "equipe-a", "--model", "chat-default", "--status", "failure", "--end-user", "alice@exemple.fr",
		"--since", "30m", "--until", "2026-11-12T10:00:00Z", "--limit", "5", "--cluster", "prod")
	until := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	want := audit.Filter{Tenant: "equipe-a", Model: "chat-default", Status: "failure", EndUser: "alice@exemple.fr",
		Since: until.Add(-30 * time.Minute), Until: until, Limit: 5}
	if len(j.queries) != 1 || j.queries[0] != want {
		t.Errorf("queries = %+v, want %+v", j.queries, want)
	}
	if j.kubeconfig != "/prod/kubeconfig" {
		t.Errorf("kubeconfig = %q, want that of cluster prod", j.kubeconfig)
	}
}

func TestAudit_defaults(t *testing.T) {
	h, j := newJournal(t)
	before := time.Now()
	h.ok("audit")
	f := j.queries[0]
	if f.Limit != 100 || f.Until.Before(before) || f.Until.Sub(f.Since) != time.Hour || f.Tenant != "" {
		t.Errorf("filter = %+v, want the last hour up to now and 100 entries", f)
	}
	if j.kubeconfig != "/nonexistent/kubeconfig" {
		t.Errorf("kubeconfig = %q, want that of cluster jazo", j.kubeconfig)
	}
}

// TestAudit_refusesBeforeConnecting pins Review Focus 3: a hostile or invalid
// value is refused in French, naming the flag, before the port-forward is
// opened and so before any request to Loki.
func TestAudit_refusesBeforeConnecting(t *testing.T) {
	h, j := newJournal(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--tenant", `a"} or {tenant=~".+`}, "Erreur : valeur de --tenant invalide « a\"} or {tenant=~\".+ »"},
		{[]string{"--status", "ok"}, "Erreur : valeur de --status invalide"},
		{[]string{"--model", `m" or "1"="1`}, "Erreur : valeur de --model invalide"},
		{[]string{"--end-user", "a | b"}, "Erreur : valeur de --end-user invalide"},
		{[]string{"--limit", "0"}, "Erreur : valeur de --limit invalide « 0 »"},
		{[]string{"--limit", "5001"}, "Erreur : valeur de --limit invalide « 5001 »"},
		{[]string{"--since", "0s"}, "Erreur : valeur de --since invalide « 0s »"},
		{[]string{"--since", "-1h"}, "Erreur : valeur de --since invalide « -1h0m0s »"},
		{[]string{"--since", "hier"}, "Erreur : valeur invalide pour l'option --since : « hier »"},
		{[]string{"--until", "hier"}, "Erreur : valeur de --until invalide « hier »"},
		{[]string{"-o", "yaml"}, "Erreur : valeur de -o invalide « yaml »"},
	} {
		_, errOut := h.fails(append([]string{"audit"}, tc.args...)...)
		if !strings.HasPrefix(errOut, tc.want) {
			t.Errorf("jazo audit %v: stderr = %q, want prefix %q", tc.args, errOut, tc.want)
		}
	}
	if j.opened != 0 {
		t.Errorf("journal opened %d times, want never", j.opened)
	}
}

func TestAudit_noReadyLokiPod(t *testing.T) {
	newHarness(t)
	prev := newKubeClient
	newKubeClient = func(string) (*kube.Client, error) {
		return &kube.Client{Typed: kubefake.NewSimpleClientset(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "jazo-audit-loki-0", Namespace: audit.LokiNamespace,
				Labels: map[string]string{"app.kubernetes.io/name": "loki", "app.kubernetes.io/instance": "jazo-audit-loki", "app.kubernetes.io/component": "single-binary"}},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		})}, nil
	}
	t.Cleanup(func() { newKubeClient = prev })
	h := &harness{t: t}
	if _, errOut := h.fails("audit"); !strings.HasPrefix(errOut, "Erreur : aucun pod Loki prêt dans jazo-monitoring") {
		t.Errorf("stderr = %q", errOut)
	}
}

const erasePrompt = "Effacer du journal d'audit toutes les entrées du locataire « equipe-a » ? Tapez son nom pour confirmer : "

const erasedMsg = "Effacement demandé pour « equipe-a ». Les entrées disparaissent des consultations en quelques minutes et du disque en quelques heures.\n"

// TestAuditErase_typedConfirmation pins Review Focus 5: the erasure needs the
// tenant name typed back, and only that tenant is erased, from the origin to
// Loki's now.
func TestAuditErase_typedConfirmation(t *testing.T) {
	h, j := newJournal(t)
	out, errOut, err := h.run("equipe-a\n", "audit", "erase", "--tenant", "equipe-a")
	if err != nil || errOut != "" {
		t.Fatalf("err = %v, stderr = %q", err, errOut)
	}
	if out != erasePrompt+erasedMsg {
		t.Errorf("stdout = %q", out)
	}
	want := []erasure{{tenant: "equipe-a", from: time.Unix(0, 0)}}
	if len(j.erased) != 1 || j.erased[0].tenant != want[0].tenant || !j.erased[0].from.Equal(want[0].from) || !j.erased[0].to.IsZero() {
		t.Errorf("erasures = %+v, want %+v", j.erased, want)
	}
	if j.stopped != j.opened {
		t.Errorf("journal opened %d, stopped %d", j.opened, j.stopped)
	}
}

func TestAuditErase_wrongNameCancels(t *testing.T) {
	h, j := newJournal(t)
	for _, answer := range []string{"equipe-b\n", "o\n", "\n"} {
		out, errOut, err := h.run(answer, "audit", "erase", "--tenant", "equipe-a")
		if err != nil || errOut != "" || out != erasePrompt+"Effacement annulé.\n" {
			t.Errorf("answer %q: err = %v, stderr = %q, stdout = %q", answer, err, errOut, out)
		}
	}
	if len(j.erased) != 0 || j.opened != 0 || j.flushes() != 0 {
		t.Errorf("erasures %+v, calls %v, journal opened %d; want none", j.erased, j.calls, j.opened)
	}
}

func TestAuditErase_nonInteractiveNeedsYes(t *testing.T) {
	h, j := newJournal(t)
	_, errOut, err := h.run("", "audit", "erase", "--tenant", "equipe-a")
	if err == nil || errOut != "Erreur : confirmation impossible : ajoutez --yes\n" {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
	if len(j.erased) != 0 || j.flushes() != 0 {
		t.Errorf("erasures = %+v, calls %v, want none", j.erased, j.calls)
	}
}

func TestAuditErase_yesAndPlatformTenant(t *testing.T) {
	h, j := newJournal(t)
	out := h.ok("audit", "erase", "--tenant", audit.PlatformTenant, "--yes")
	if !strings.HasPrefix(out, "Effacement demandé pour « _platform ».") {
		t.Errorf("stdout = %q", out)
	}
	if len(j.erased) != 1 || j.erased[0].tenant != audit.PlatformTenant {
		t.Errorf("erasures = %+v", j.erased)
	}
}

func TestAuditErase_refusals(t *testing.T) {
	h, j := newJournal(t)
	if _, errOut := h.fails("audit", "erase", "--yes"); errOut != "Erreur : option obligatoire manquante : --tenant\n" {
		t.Errorf("missing tenant: stderr = %q", errOut)
	}
	if _, errOut := h.fails("audit", "erase", "--tenant", `a"} or {tenant=~".+`, "--yes"); !strings.HasPrefix(errOut, "Erreur : valeur de --tenant invalide") {
		t.Errorf("hostile tenant: stderr = %q", errOut)
	}
	if j.opened != 0 || j.flushes() != 0 {
		t.Errorf("journal opened %d times, calls %v, want never", j.opened, j.calls)
	}
}

// TestAuditErase_flushFollowsTheRequest: the chunks still in the memory of
// Loki are written after the request is recorded, so that the compactor sees
// every entry older than the request when it processes it.
func TestAuditErase_flushFollowsTheRequest(t *testing.T) {
	h, j := newJournal(t)
	out := h.ok("audit", "erase", "--tenant", "equipe-a", "--yes")
	if out != erasedMsg {
		t.Errorf("stdout = %q, want %q", out, erasedMsg)
	}
	if strings.Join(j.calls, ",") != "erase,flush" {
		t.Errorf("calls = %v, want [erase flush]", j.calls)
	}
	if j.stopped != j.opened {
		t.Errorf("journal opened %d, stopped %d", j.opened, j.stopped)
	}
}

func TestAuditErase_flushFailure(t *testing.T) {
	h, j := newJournal(t)
	j.flushErr = errors.New("réponse HTTP 500 de Loki à l'écriture forcée des entrées récentes")
	out, errOut := h.fails("audit", "erase", "--tenant", "equipe-a", "--yes")
	want := "Erreur : la demande d'effacement de « equipe-a » est enregistrée, mais l'écriture forcée des entrées récentes a échoué " +
		"(réponse HTTP 500 de Loki à l'écriture forcée des entrées récentes) : relancez la commande, " +
		"sans quoi les entrées des dernières heures resteraient sur le disque\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
	if strings.Contains(out, "Effacement demandé") {
		t.Errorf("stdout = %q, want no success message", out)
	}
	if strings.Join(j.calls, ",") != "erase,flush" {
		t.Errorf("calls = %v, want [erase flush]", j.calls)
	}
}

func TestAuditErase_eraseFailureDoesNotFlush(t *testing.T) {
	h, j := newJournal(t)
	j.eraseErr = errors.New("réponse HTTP 400 de Loki à la demande d'effacement")
	out, errOut := h.fails("audit", "erase", "--tenant", "equipe-a", "--yes")
	if errOut != "Erreur : réponse HTTP 400 de Loki à la demande d'effacement\n" {
		t.Errorf("stderr = %q", errOut)
	}
	if strings.Contains(out, "Effacement demandé") {
		t.Errorf("stdout = %q, want no success message", out)
	}
	if strings.Join(j.calls, ",") != "erase" {
		t.Errorf("calls = %v, want [erase] only", j.calls)
	}
}

// TestTenantDelete_keepsTheJournal pins Review Focus 5: deleting a tenant
// does not touch its audit entries.
func TestTenantDelete_keepsTheJournal(t *testing.T) {
	_, j := newJournal(t)
	h := newHarness(t, tenant("acme", "Acme", 0, 0))
	if out := h.ok("tenant", "delete", "acme", "--yes"); out != "Locataire acme supprimé\n" {
		t.Errorf("stdout = %q", out)
	}
	if j.opened != 0 || len(j.erased) != 0 {
		t.Errorf("journal opened %d times, erasures %+v; want none", j.opened, j.erased)
	}
}

// TestAudit_tableEscapesControlCharacters: values written by API callers
// cannot run terminal escape sequences nor break the table.
func TestAudit_tableEscapesControlCharacters(t *testing.T) {
	hostile := entryA
	hostile.EndUser = "eve\x1b[31m\nrouge"
	hostile.Model = "m\x1b]0;titre\x07"
	hostile.Key = "k\r"
	h, _ := newJournal(t, hostile, entryP)
	out := h.ok("audit")
	if strings.ContainsAny(out, "\x1b\x07\r") {
		t.Errorf("table output holds a control character: %q", out)
	}
	if n := strings.Count(out, "\n"); n != 3 {
		t.Errorf("%d lines, want 3 (header and one per entry): %q", n, out)
	}
	if !strings.Contains(out, `"eve\x1b[31m\nrouge"`) {
		t.Errorf("end user not rendered escaped: %q", out)
	}
	j := h.ok("audit", "-o", "json")
	var got []audit.Entry
	if err := json.Unmarshal([]byte(j), &got); err != nil || got[0].EndUser != hostile.EndUser {
		t.Errorf("json must keep the value as stored: %v %+v", err, got)
	}
}

func TestAuditErasures_table(t *testing.T) {
	h, j := newJournal(t)
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	j.erasureList = []audit.Erasure{
		{Tenant: "", From: time.Unix(0, 0), To: at.Add(time.Hour), CreatedAt: at.Add(time.Hour), Status: "received"},
		{Tenant: "equipe-a", From: time.Unix(0, 0), To: at, CreatedAt: at, Status: "processed"},
		{Tenant: audit.PlatformTenant, From: at.Add(-48 * time.Hour), To: at, CreatedAt: at.Add(-time.Hour), Status: "50% Complete"},
		{Tenant: "x\x1b[31m", From: time.Unix(0, 0), To: at, CreatedAt: at, Status: "unknown"},
	}
	out := h.ok("audit", "erasures")
	for _, want := range []string{
		"DEMANDÉE LE", "LOCATAIRE", "DÉBUT", "FIN", "STATUT",
		"2026-11-15T11:00:00Z  (hors JAZO)  origine", "reçue",
		"2026-11-15T10:00:00Z  equipe-a  ", "traitée",
		"_platform", "2026-11-13T10:00:00Z", "50 % effectuée", "inconnu",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("control character in the table: %q", out)
	}
	if j.opened != 1 || j.stopped != 1 || len(j.calls) != 1 || j.calls[0] != "erasures" {
		t.Errorf("opened %d, stopped %d, calls %v", j.opened, j.stopped, j.calls)
	}
}

func TestAuditErasures_emptyAndJSON(t *testing.T) {
	h, j := newJournal(t)
	if out := h.ok("audit", "erasures"); out != "Aucune demande d'effacement.\n" {
		t.Errorf("table: %q", out)
	}
	if out := h.ok("audit", "erasures", "-o", "json"); out != "[]\n" {
		t.Errorf("json: %q", out)
	}
	at := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	j.erasureList = []audit.Erasure{{Tenant: "", From: time.Unix(0, 0), To: at, CreatedAt: at, Status: "received"}}
	var got []map[string]any
	if err := json.Unmarshal([]byte(h.ok("audit", "erasures", "-o", "json")), &got); err != nil || len(got) != 1 ||
		got[0]["tenant"] != "" || got[0]["status"] != "received" || got[0]["createdAt"] != "2026-11-15T10:00:00Z" {
		t.Errorf("json: %v %v", got, err)
	}
	if _, errOut := h.fails("audit", "erasures", "-o", "yaml"); !strings.HasPrefix(errOut, "Erreur : valeur de -o invalide « yaml »") {
		t.Errorf("stderr = %q", errOut)
	}
	j.listErr = errors.New("boom")
	if _, errOut := h.fails("audit", "erasures"); !strings.HasPrefix(errOut, "Erreur : boom") {
		t.Errorf("stderr = %q", errOut)
	}
}
