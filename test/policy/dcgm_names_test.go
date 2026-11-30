// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package policy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"jazo.ai/platform/internal/fakedcgm"
)

// parseExposition decodes a Prometheus text exposition.
func parseExposition(t *testing.T, text string) map[string]*dto.MetricFamily {
	t.Helper()
	p := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := p.TextToMetricFamilies(strings.NewReader(text))
	if err != nil {
		t.Fatalf("exposition does not parse: %v", err)
	}
	return fams
}

func labelNames(f *dto.MetricFamily) map[string]bool {
	out := map[string]bool{}
	for _, m := range f.Metric {
		for _, l := range m.Label {
			out[l.GetName()] = true
		}
	}
	return out
}

// TestFakeDCGM_namesAreRealDCGMNames checks that the metric names, HELP, TYPE
// and labels of the fake exporter of the local profile are a subset of those of
// dcgm-exporter 4.9.0 (testdata/dcgm-4.9.0-sample.txt, a capture of the
// lab, 11 Nov 2026), so that the J3 Grafana queries are the same on every
// profile.
func TestFakeDCGM_namesAreRealDCGMNames(t *testing.T) {
	raw, err := os.ReadFile("testdata/dcgm-4.9.0-sample.txt")
	if err != nil {
		t.Fatal(err)
	}
	upstream := parseExposition(t, string(raw))

	srv := httptest.NewServer(fakedcgm.Handler(time.Now, "n"))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	fake := parseExposition(t, string(b))

	if len(fake) == 0 {
		t.Fatal("the fake exporter exposes no metric")
	}
	for name, f := range fake {
		r, ok := upstream[name]
		if !ok {
			t.Errorf("fake metric %s is not in the dcgm-exporter 4.9.0 sample", name)
			continue
		}
		if f.GetType() != r.GetType() || f.GetHelp() != r.GetHelp() {
			t.Errorf("%s: fake is %v %q, dcgm-exporter 4.9.0 is %v %q", name, f.GetType(), f.GetHelp(), r.GetType(), r.GetHelp())
		}
		realLabels := labelNames(r)
		for l := range labelNames(f) {
			if !realLabels[l] {
				t.Errorf("%s: fake label %q is not in the dcgm-exporter 4.9.0 sample", name, l)
			}
		}
	}
	// The metrics J3 reads must all be there, and with the labels it selects on.
	for _, name := range []string{
		"DCGM_FI_DEV_GPU_UTIL_RATIO", "DCGM_FI_DEV_FB_USED_BYTES", "DCGM_FI_DEV_FB_FREE_BYTES",
		"DCGM_FI_DEV_BOARD_POWER_WATTS", "DCGM_FI_DEV_GPU_TEMP_CELSIUS",
	} {
		f := fake[name]
		if f == nil {
			t.Errorf("fake exporter lacks %s", name)
			continue
		}
		got := labelNames(f)
		for _, l := range []string{"gpu", "UUID", "modelName", "hostname", "pod", "namespace", "container", "DCGM_FI_SYSTEM_DRIVER_VERSION"} {
			if !got[l] {
				t.Errorf("fake %s lacks label %s", name, l)
			}
		}
	}
}
