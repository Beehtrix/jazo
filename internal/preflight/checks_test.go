// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"testing"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/execx"
)

const (
	dockerInfoKey = "docker info --format {{json .}}"
	k3dKey        = "k3d version"
)

func dockerInfoResp(mem int64) execx.FakeResponse {
	return execx.FakeResponse{Stdout: fmt.Sprintf(`{"MemTotal":%d,"Architecture":"aarch64","ServerVersion":"27.0.1"}`, mem)}
}

func okListen(string, string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// runChecks runs every check and indexes the results by name.
func runChecks(t *testing.T, cfg *config.Config, r execx.Runner, listen func(string, string) (net.Listener, error)) map[string]Result {
	t.Helper()
	results, _ := RunAll(context.Background(), Checks(cfg, r, listen))
	byName := map[string]Result{}
	for _, res := range results {
		byName[res.Name] = res
	}
	return byName
}

func localCfg() *config.Config { return config.Default(config.ProfileLocal) }

func TestDockerDaemon_down_fails(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: {Err: errors.New("cannot connect")},
		k3dKey:        {Stdout: "k3d version v5.9.0\n"},
	}}
	res := runChecks(t, localCfg(), f, okListen)["docker-daemon"]
	if res.OK {
		t.Fatal("expected docker-daemon to fail")
	}
	if !strings.Contains(res.Fix, "open -a Docker") {
		t.Errorf("Fix = %q, want it to contain 'open -a Docker'", res.Fix)
	}
}

func memResult(t *testing.T, mem int64) Result {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: dockerInfoResp(mem),
		k3dKey:        {Stdout: "k3d version v5.9.0\n"},
	}}
	return runChecks(t, localCfg(), f, okListen)["docker-memory"]
}

func TestDockerMemory_below_8Gi_fails(t *testing.T) {
	res := memResult(t, 4294967296)
	if res.OK {
		t.Fatal("expected docker-memory to fail at 4 GiB")
	}
	if !strings.Contains(res.Fix, "8 Go") {
		t.Errorf("Fix = %q, want it to contain '8 Go'", res.Fix)
	}
}

func TestDockerMemory_at_8Gi_passes(t *testing.T) {
	if res := memResult(t, 8589934592); !res.OK {
		t.Errorf("expected pass at 8 GiB: %+v", res)
	}
}

func TestDockerMemory_desktop8GB_passes(t *testing.T) {
	if res := memResult(t, 8217382912); !res.OK {
		t.Errorf("expected pass for Docker Desktop 8 GB VM: %+v", res)
	}
}

func TestDockerArch_reports_architecture(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: dockerInfoResp(8589934592),
		k3dKey:        {Stdout: "k3d version v5.9.0\n"},
	}}
	res := runChecks(t, localCfg(), f, okListen)["docker-arch"]
	if !res.OK || !strings.Contains(res.Message, "aarch64") {
		t.Errorf("unexpected docker-arch result: %+v", res)
	}
}

func TestK3dVersion(t *testing.T) {
	cases := []struct {
		out string
		ok  bool
	}{
		{"k3d version v5.4.0\nk3s version v1.27.0-k3s1 (default)\n", false},
		{"k3d version v5.6.0\n", true},
		{"k3d version v5.9.0\nk3s version v1.33.1-k3s1 (default)\n", true},
	}
	for _, c := range cases {
		f := &execx.Fake{Responses: map[string]execx.FakeResponse{
			dockerInfoKey: dockerInfoResp(8589934592),
			k3dKey:        {Stdout: c.out},
		}}
		res := runChecks(t, localCfg(), f, okListen)["k3d-version"]
		if res.OK != c.ok {
			t.Errorf("k3d output %q: OK = %v, want %v (%+v)", c.out, res.OK, c.ok, res)
		}
	}
}

func TestK3dVersion_tooOld_fails(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: dockerInfoResp(8589934592),
		k3dKey:        {Stdout: "k3d version v5.4.0\n"},
	}}
	res := runChecks(t, localCfg(), f, okListen)["k3d-version"]
	if res.OK || res.Fix == "" {
		t.Errorf("expected failure with a fix: %+v", res)
	}
}

func TestPortFree_reports_busy_port(t *testing.T) {
	for _, busyAddr := range []string{"127.0.0.1:8443", ":8443"} {
		t.Run(busyAddr, func(t *testing.T) { testPortBusy(t, busyAddr) })
	}
}

func testPortBusy(t *testing.T, busyAddr string) {
	cfg := localCfg()
	cfg.Ports.HTTPS = 8443
	var addrs []string
	listen := func(network, addr string) (net.Listener, error) {
		addrs = append(addrs, addr)
		if addr == busyAddr {
			return nil, syscall.EADDRINUSE
		}
		return okListen(network, addr)
	}
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: dockerInfoResp(8589934592),
		k3dKey:        {Stdout: "k3d version v5.9.0\n"},
	}}
	res := runChecks(t, cfg, f, listen)
	if got := res["port-https"]; got.OK || !strings.Contains(got.Message, "8443") {
		t.Errorf("port-https: %+v", got)
	}
	if got := res["port-http"]; !got.OK {
		t.Errorf("port-http should pass: %+v", got)
	}
	for _, want := range []string{"127.0.0.1:8080", ":8080", "127.0.0.1:8443"} {
		if !slices.Contains(addrs, want) {
			t.Errorf("listen addresses = %v, missing %q", addrs, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInternetCheck_onlyWhenAllowed(t *testing.T) {
	f := &execx.Fake{Responses: map[string]execx.FakeResponse{
		dockerInfoKey: dockerInfoResp(8589934592),
		k3dKey:        {Stdout: "k3d version v5.9.0\n"},
	}}
	off := localCfg()
	off.AllowInternet = false
	offResults := runChecks(t, off, f, okListen)
	if _, ok := offResults["internet"]; ok {
		t.Error("internet check must be absent when AllowInternet is false")
	}
	mirror, ok := offResults["model-mirror"]
	if !ok || mirror.OK ||
		mirror.Message != "allowInternet est désactivé et aucun miroir n'est configuré en J1" ||
		mirror.Fix != "activez allowInternet ou attendez le miroir (J4)" {
		t.Errorf("model-mirror must fail when AllowInternet is false: %+v (present=%v)", mirror, ok)
	}

	cfg := localCfg()
	cfg.AllowInternet = true
	var method string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		method = r.Method
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	results, _ := RunAll(context.Background(), checksWithClient(cfg, f, okListen, client))
	var got *Result
	for i := range results {
		switch results[i].Name {
		case "internet":
			got = &results[i]
		case "model-mirror":
			t.Error("model-mirror check must be absent when AllowInternet is true")
		}
	}
	if got == nil || !got.OK || method != http.MethodHead {
		t.Errorf("internet check: %+v method=%s", got, method)
	}

}

func TestRunAll_okOnlyWhenAllPass(t *testing.T) {
	pass := func(context.Context) Result { return Result{Name: "a", OK: true} }
	fail := func(context.Context) Result { return Result{Name: "b", OK: false, Fix: "x"} }

	results, ok := RunAll(context.Background(), []Check{pass, pass})
	if !ok || len(results) != 2 {
		t.Errorf("all pass: ok=%v results=%d", ok, len(results))
	}
	results, ok = RunAll(context.Background(), []Check{pass, fail})
	if ok || len(results) != 2 {
		t.Errorf("one fail: ok=%v results=%d", ok, len(results))
	}
}

func TestRender_showsFixOnFailure(t *testing.T) {
	var sb strings.Builder
	Render(&sb, []Result{
		{Name: "a", OK: true, Message: "bon"},
		{Name: "b", OK: false, Message: "mauvais", Fix: "réparez"},
	})
	out := sb.String()
	for _, want := range []string{"✔", "✘", "a", "bon", "mauvais", "→ réparez"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}
