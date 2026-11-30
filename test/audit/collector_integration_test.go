// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

//go:build integration

// Package audit proves, against the pinned collector image and without a
// cluster, that the audit collector configuration of platform-core keeps only
// the closed list of audit fields (audit.Fields) and refuses unauthenticated
// requests.
package audit

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"jazo.ai/platform/internal/audit"
)

const (
	// collectorImage is the pinned collector image (platform-core/VERSIONS.md).
	collectorImage = "otel/opentelemetry-collector-contrib:0.163.2"
	configMapFile  = "../../platform-core/components/audit/collector-config.yaml"
	versionsFile   = "../../platform-core/VERSIONS.md"
	fixture        = "testdata/standard_logging.ndjson"
	canary         = "CANARY-J3A"
	tokenHeader    = "X-Jazo-Audit-Token"
	// testToken is a fixed dummy value, never a real secret.
	testToken = "jazo-j3a-test-token"
)

// canaryPaths are the fields of the fixture that the collector must drop; each
// of them carries the canary in every line (future_field only in the line that
// has it).
var canaryPaths = [][]string{
	{"messages"}, {"response"}, {"model_parameters"}, {"metadata", "requester_metadata"},
	{"hidden_params"}, {"requester_ip_address"}, {"request_tags"}, {"error_str"},
}

// relayConfig returns the relay key of the ConfigMap, with the Flux escape $$
// turned into $ as Flux does, and its exporters replaced by a file exporter
// writing to /out/audit.json.
func relayConfig(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(configMapFile)
	if err != nil {
		t.Fatal(err)
	}
	var cm struct {
		Kind string            `json:"kind"`
		Data map[string]string `json:"data"`
	}
	if err := yaml.Unmarshal(raw, &cm); err != nil {
		t.Fatal(err)
	}
	relay, ok := cm.Data["relay"]
	if cm.Kind != "ConfigMap" || !ok {
		t.Fatalf("%s: want a ConfigMap with a relay key", configMapFile)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(strings.ReplaceAll(relay, "$$", "$")), &cfg); err != nil {
		t.Fatalf("relay: %v", err)
	}
	cfg["exporters"] = map[string]any{"file/test": map[string]any{"path": "/out/audit.json", "flush_interval": "100ms"}}
	service, _ := cfg["service"].(map[string]any)
	pipelines, _ := service["pipelines"].(map[string]any)
	if len(pipelines) == 0 {
		t.Fatal("relay: no pipeline")
	}
	for name, p := range pipelines {
		m, _ := p.(map[string]any)
		if m == nil {
			t.Fatalf("relay: pipeline %s is empty", name)
		}
		m["exporters"] = []any{"file/test"}
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// collector is a running collector container.
type collector struct {
	url  string // base URL of the webhook receiver
	out  string // file written by the file exporter
	name string // container name
}

// logs returns the collector container's own output (stdout and stderr).
func (c collector) logs(t *testing.T) []byte {
	t.Helper()
	out, err := exec.Command("docker", "logs", c.name).CombinedOutput()
	if err != nil {
		t.Fatalf("docker logs %s: %v: %s", c.name, err, out)
	}
	return out
}

// startCollector runs the pinned image with the relay configuration; it skips
// the test without Docker.
func startCollector(t *testing.T) collector {
	t.Helper()
	versions, err := os.ReadFile(versionsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(versions, []byte("`"+collectorImage+"`")) {
		t.Fatalf("%s does not pin %s", versionsFile, collectorImage)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not found on PATH: skipping collector integration test")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker daemon not reachable: skipping collector integration test")
	}
	cfgDir, outDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "relay.yaml"), relayConfig(t), 0o644); err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	name := "jazo-j3a-t1-" + hex.EncodeToString(suffix)
	out, err := exec.Command("docker", "run", "-d", "--name", name,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-e", "JAZO_AUDIT_TOKEN="+testToken,
		// The internal telemetry listens on the pod address, which the
		// chart sets in-cluster; here, the loopback of the container.
		"-e", "MY_POD_IP=127.0.0.1",
		"-v", cfgDir+":/etc/jazo:ro", "-v", outDir+":/out",
		"-p", "127.0.0.1::8088", "-p", "127.0.0.1::13133",
		collectorImage, "--config", "/etc/jazo/relay.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("docker run: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("collector logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})
	port := func(p string) string {
		b, err := exec.Command("docker", "port", name, p).Output()
		if err != nil {
			t.Fatalf("docker port %s: %v", p, err)
		}
		line := strings.Fields(string(b))[0]
		return line[strings.LastIndex(line, ":")+1:]
	}
	health := "http://127.0.0.1:" + port("13133") + "/"
	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := http.Get(health)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("collector not healthy after 60s (last error %v)", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return collector{url: "http://127.0.0.1:" + port("8088"), out: filepath.Join(outDir, "audit.json"), name: name}
}

// post sends body to /audit, with the token header when token is not empty,
// and returns the status code.
func (c collector) post(t *testing.T, body []byte, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.url+"/audit", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set(tokenHeader, token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// otlpValue is the subset of an OTLP JSON AnyValue used here.
type otlpValue struct {
	StringValue *string `json:"stringValue"`
}

type otlpKV struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

type otlpLogs struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []otlpKV `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			LogRecords []struct {
				TimeUnixNano string    `json:"timeUnixNano"`
				Body         otlpValue `json:"body"`
				Attributes   []otlpKV  `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

// record is one exported log record.
type record struct {
	resource map[string]string
	attrs    []otlpKV
	time     string
	body     string
}

// readRecords decodes the file exporter output.
func readRecords(t *testing.T, raw []byte) []record {
	t.Helper()
	var out []record
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var l otlpLogs
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("collector output: %v", err)
		}
		for _, rl := range l.ResourceLogs {
			res := map[string]string{}
			for _, a := range rl.Resource.Attributes {
				if a.Value.StringValue == nil {
					t.Errorf("resource attribute %s is not a string", a.Key)
					continue
				}
				res[a.Key] = *a.Value.StringValue
			}
			for _, sl := range rl.ScopeLogs {
				for _, lr := range sl.LogRecords {
					if lr.Body.StringValue == nil {
						t.Errorf("log record body is not a string")
						continue
					}
					out = append(out, record{resource: res, attrs: lr.Attributes, time: lr.TimeUnixNano, body: *lr.Body.StringValue})
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// completeLines drops a last line without its newline: the file exporter
// may be writing it.
func completeLines(raw []byte) []byte {
	return raw[:bytes.LastIndexByte(raw, '\n')+1]
}

// waitRecords polls the exporter file until it holds want records, then waits
// one more flush to catch any extra record. Only complete lines are parsed.
func waitRecords(t *testing.T, c collector, want int) ([]byte, []record) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		raw, err := os.ReadFile(c.out)
		if err == nil && len(readRecords(t, completeLines(raw))) >= want {
			time.Sleep(time.Second)
			raw, _ = os.ReadFile(c.out)
			raw = completeLines(raw)
			return raw, readRecords(t, raw)
		}
		if time.Now().After(deadline) {
			t.Fatalf("collector wrote fewer than %d records in 30s (read error %v)", want, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestCompleteLines checks that a line still being written by the file
// exporter (no trailing newline yet) is left out.
func TestCompleteLines(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{`{"a":1`, ""},
		{"{\"a\":1}\n", "{\"a\":1}\n"},
		{"{\"a\":1}\n{\"b\":", "{\"a\":1}\n"},
	} {
		if got := string(completeLines([]byte(c.in))); got != c.want {
			t.Errorf("completeLines(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// lookupPath follows a path of keys in a decoded JSON object.
func lookupPath(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, k := range path {
		o, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = o[k]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// fixtureLines returns the fixture lines decoded, after checking that every
// dropped field carries the canary.
func fixtureLines(t *testing.T) ([]byte, []map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for i, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("fixture line %d: %v", i+1, err)
		}
		paths := canaryPaths
		if _, ok := m["future_field"]; ok {
			paths = append(slices.Clone(paths), []string{"future_field"})
		}
		for _, p := range paths {
			v, ok := lookupPath(m, p)
			b, _ := json.Marshal(v)
			if !ok || !bytes.Contains(b, []byte(canary)) {
				t.Errorf("fixture line %d: %s does not carry %s", i+1, strings.Join(p, "."), canary)
			}
		}
		lines = append(lines, m)
	}
	if len(lines) != 4 {
		t.Fatalf("fixture has %d lines, want 4", len(lines))
	}
	if _, ok := lines[3]["future_field"]; !ok {
		t.Fatal("fixture line 4 has no future_field")
	}
	return raw, lines
}

// TestCollector_keepsOnlyAuditFields sends the four reference payloads, a line
// that is not JSON and an empty line, and checks that exactly four records
// leave the collector, holding only the audit fields, with none of the
// dropped values.
func TestCollector_keepsOnlyAuditFields(t *testing.T) {
	raw, lines := fixtureLines(t)
	c := startCollector(t)

	body := append(bytes.TrimRight(raw, "\n"), []byte("\nnot json "+canary+"\n")...)
	if code := c.post(t, body, testToken); code != http.StatusOK {
		t.Fatalf("POST /audit: status %d, want 200", code)
	}
	out, recs := waitRecords(t, c, 4)
	if bytes.Contains(out, []byte(canary)) {
		t.Errorf("collector output contains %s:\n%s", canary, out)
	}
	// A parse error of the processors (error_mode: ignore) may quote the
	// line it rejects: the collector's own logs must not hold the canary.
	// The startup line proves the scan reads the collector's output: an
	// empty docker logs would pass the canary check vacuously.
	logs := c.logs(t)
	if !bytes.Contains(logs, []byte("Everything is ready")) {
		t.Errorf("collector logs lack the startup line « Everything is ready »: the canary scan would be vacuous:\n%s", logs)
	}
	if bytes.Contains(logs, []byte(canary)) {
		t.Errorf("collector logs contain %s:\n%s", canary, logs)
	}
	if len(recs) != 4 {
		t.Fatalf("%d records, want 4:\n%s", len(recs), out)
	}

	byID := map[string]map[string]any{}
	for _, l := range lines {
		byID[l["id"].(string)] = l
	}
	seen := map[string]bool{}
	for _, r := range recs {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal([]byte(r.body), &keys); err != nil {
			t.Errorf("body %q is not a JSON object: %v", r.body, err)
			continue
		}
		for k := range keys {
			if !slices.Contains(audit.Fields, k) {
				t.Errorf("body key %q is not in audit.Fields: %s", k, r.body)
			}
		}
		dec := json.NewDecoder(strings.NewReader(r.body))
		dec.DisallowUnknownFields()
		var e audit.Entry
		if err := dec.Decode(&e); err != nil {
			t.Errorf("body does not decode into audit.Entry: %v: %s", err, r.body)
			continue
		}
		in, ok := byID[e.ID]
		if !ok || seen[e.ID] {
			t.Errorf("unexpected or duplicate record id %q", e.ID)
			continue
		}
		seen[e.ID] = true
		checkEntry(t, e, in)
		checkRecord(t, r, e, in)
	}
}

// str returns the string at path in m, or "" when it is absent or null.
func str(m map[string]any, path ...string) string {
	v, _ := lookupPath(m, path)
	s, _ := v.(string)
	return s
}

func num(m map[string]any, key string) float64 {
	f, _ := m[key].(float64)
	return f
}

// checkEntry compares an audit entry with the payload it comes from.
func checkEntry(t *testing.T, e audit.Entry, in map[string]any) {
	t.Helper()
	tenant := str(in, "metadata", "user_api_key_team_id")
	if tenant == "" {
		tenant = audit.PlatformTenant
	}
	want := audit.Entry{
		ID:               str(in, "id"),
		Tenant:           tenant,
		Key:              str(in, "metadata", "user_api_key_alias"),
		Model:            str(in, "model_group"),
		ServedModel:      str(in, "model"),
		Backend:          strings.Split(strings.TrimPrefix(str(in, "api_base"), "http://"), ":")[0],
		CallType:         str(in, "call_type"),
		PromptTokens:     int64(num(in, "prompt_tokens")),
		CompletionTokens: int64(num(in, "completion_tokens")),
		LatencyMS:        int64(math.Round(num(in, "response_time") * 1000)),
		Status:           str(in, "status"),
		ErrorCode:        str(in, "error_information", "error_code"),
		ErrorClass:       str(in, "error_information", "error_class"),
		EndUser:          str(in, "end_user"),
	}
	end := endTime(in)
	if d := e.Time.Sub(end); d < -time.Microsecond || d > time.Microsecond {
		t.Errorf("%s: time %v, want endTime %v", want.ID, e.Time, end)
	}
	if e.Time.Location() != time.UTC {
		t.Errorf("%s: time %v is not in UTC", want.ID, e.Time)
	}
	got := e
	got.Time = time.Time{}
	if got != want {
		t.Errorf("%s: entry\n%+v\nwant\n%+v", want.ID, got, want)
	}
}

// endTime returns the payload endTime (float seconds) as a time, to the
// microsecond.
func endTime(in map[string]any) time.Time {
	us := int64(math.Round(num(in, "endTime") * 1e6))
	return time.UnixMicro(us).UTC()
}

// checkRecord checks the resource attributes (future Loki labels) and the
// timestamp of a record.
func checkRecord(t *testing.T, r record, e audit.Entry, in map[string]any) {
	t.Helper()
	wantRes := map[string]string{"service.name": audit.ServiceName, "tenant": e.Tenant, "status": e.Status}
	if len(r.resource) != len(wantRes) {
		t.Errorf("%s: resource attributes %v, want exactly %v", e.ID, r.resource, wantRes)
	}
	for k, v := range wantRes {
		if r.resource[k] != v {
			t.Errorf("%s: resource attribute %s = %q, want %q", e.ID, k, r.resource[k], v)
		}
	}
	if len(r.attrs) != 0 {
		t.Errorf("%s: log record attributes %v, want none", e.ID, r.attrs)
	}
	var ns int64
	if _, err := fmt.Sscan(r.time, &ns); err != nil {
		t.Errorf("%s: timeUnixNano %q: %v", e.ID, r.time, err)
	}
	if d := time.Unix(0, ns).Sub(endTime(in)); d < -time.Microsecond || d > time.Microsecond {
		t.Errorf("%s: record time %v, want endTime %v", e.ID, time.Unix(0, ns).UTC(), endTime(in))
	}
}

// TestCollector_rejectsMissingToken checks that a request without the token,
// or with another value, gets 401 and leaves no record: the only record
// written is the one of the authenticated request sent afterwards.
func TestCollector_rejectsMissingToken(t *testing.T) {
	raw, lines := fixtureLines(t)
	c := startCollector(t)
	for name, token := range map[string]string{"no header": "", "wrong token": "not-the-token"} {
		if code := c.post(t, raw, token); code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, code)
		}
	}
	first := bytes.SplitN(raw, []byte("\n"), 2)[0]
	if code := c.post(t, first, testToken); code != http.StatusOK {
		t.Fatalf("authenticated POST: status %d, want 200", code)
	}
	out, recs := waitRecords(t, c, 1)
	if len(recs) != 1 {
		t.Fatalf("%d records, want only the authenticated one:\n%s", len(recs), out)
	}
	var e audit.Entry
	if err := json.Unmarshal([]byte(recs[0].body), &e); err != nil || e.ID != lines[0]["id"] {
		t.Errorf("record %s (%v), want id %v", recs[0].body, err, lines[0]["id"])
	}
}
