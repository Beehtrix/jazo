// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package fakedcgm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

var t0 = time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

func scrape(t *testing.T, now time.Time) (string, map[string]*dto.MetricFamily) {
	t.Helper()
	srv := httptest.NewServer(Handler(func() time.Time { return now }, "fake-node"))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	p := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := p.TextToMetricFamilies(strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("exposition does not parse: %v\n%s", err, b)
	}
	return string(b), fams
}

func labels(m *dto.Metric) map[string]string {
	out := map[string]string{}
	for _, l := range m.Label {
		out[l.GetName()] = l.GetValue()
	}
	return out
}

func TestMetrics_twoGPUsWithDCGMLabels(t *testing.T) {
	_, fams := scrape(t, t0)
	for _, name := range []string{
		"DCGM_FI_DEV_GPU_UTIL_RATIO", "DCGM_FI_DEV_FB_USED_BYTES", "DCGM_FI_DEV_FB_FREE_BYTES",
		"DCGM_FI_DEV_BOARD_POWER_WATTS", "DCGM_FI_DEV_GPU_TEMP_CELSIUS",
	} {
		f := fams[name]
		if f == nil {
			t.Fatalf("metric %s missing", name)
		}
		if f.GetType() != dto.MetricType_GAUGE {
			t.Errorf("%s: type %v, want gauge", name, f.GetType())
		}
		if len(f.Metric) != 2 {
			t.Fatalf("%s: %d samples, want 2 GPUs", name, len(f.Metric))
		}
		for i, m := range f.Metric {
			l := labels(m)
			if l["gpu"] != string(rune('0'+i)) || l["modelName"] != "NVIDIA L4" || l["hostname"] != "fake-node" || l["DCGM_FI_SYSTEM_DRIVER_VERSION"] == "" ||
				l["UUID"] == "" || !strings.HasPrefix(l["namespace"], "tenant-") || l["pod"] == "" || l["container"] == "" {
				t.Errorf("%s sample %d: labels %v", name, i, l)
			}
		}
	}
}

func TestMetrics_framebufferAddsUp(t *testing.T) {
	const total = 23034 * 1024 * 1024
	for _, off := range []time.Duration{0, 37 * time.Second, 4 * time.Minute} {
		_, fams := scrape(t, t0.Add(off))
		for i := 0; i < 2; i++ {
			used := fams["DCGM_FI_DEV_FB_USED_BYTES"].Metric[i].Gauge.GetValue()
			free := fams["DCGM_FI_DEV_FB_FREE_BYTES"].Metric[i].Gauge.GetValue()
			if used+free != total {
				t.Errorf("offset %v gpu %d: used+free = %v, want %d", off, i, used+free, total)
			}
			if u := fams["DCGM_FI_DEV_GPU_UTIL_RATIO"].Metric[i].Gauge.GetValue(); u < 0 || u > 1 {
				t.Errorf("utilization %v outside [0,1]", u)
			}
		}
	}
}

func TestMetrics_deterministicReplay(t *testing.T) {
	a, _ := scrape(t, t0.Add(123*time.Second))
	b, _ := scrape(t, t0.Add(123*time.Second))
	if a != b {
		t.Error("same instant, different exposition")
	}
	c, _ := scrape(t, t0.Add(123*time.Second+Period))
	if a != c {
		t.Error("one period later, different exposition: the curve must replay")
	}
	d, _ := scrape(t, t0.Add(150*time.Second))
	if a == d {
		t.Error("the load does not vary with time")
	}
}

func TestHealthz(t *testing.T) {
	srv := httptest.NewServer(Handler(time.Now, "n"))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("/healthz = %d", resp.StatusCode)
	}
}
