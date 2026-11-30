// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package fakedcgm serves a stand-in for the DCGM exporter on clusters
// without a GPU (the local profile): the same metric names, HELP, TYPE and
// labels as dcgm-exporter 4.9.0, so that the Grafana queries of J3 are the
// same on every profile. test/policy checks the names and labels against a
// sample of the real exposition.
package fakedcgm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Period is the length of the replayed load curve: the load is a pure function
// of the time modulo Period, so the same instant always gives the same values.
const Period = 10 * time.Minute

const (
	modelName = "NVIDIA L4"
	// driverVersion is the driver of the lab capture (label DCGM_FI_SYSTEM_DRIVER_VERSION).
	driverVersion = "595.91.07"
	// framebufferBytes is the framebuffer of an L4 (23 034 MiB).
	framebufferBytes = 23034 * 1024 * 1024
)

// The load is attributed to fictitious tenant pods. With a real KAI fraction,
// DCGM attributes the GPU to the reservation pod of KAI instead
// (namespace="kai-resource-reservation", container="resource-reservation"):
// see docs/architecture.md §8.

// gpu is a simulated GPU and the fictitious pod its utilization is attributed to.
type gpu struct {
	index, uuid, pciBusID, device string
	namespace, pod, container     string
	// phase offsets the load curve, in fractions of Period; base and swing
	// give the utilization range (base +/- swing).
	phase, base, swing float64
}

var gpus = []gpu{
	{"0", "GPU-5f1c2a3e-0b9d-4c55-8e11-6a7d3b2c1d00", "00000000:00:05.0", "nvidia0",
		"tenant-a", "vllm-qwen2-5-7b-6d9f7c5b8-x2k4q", "vllm", 0, 0.55, 0.35},
	{"1", "GPU-8b4e7d90-2c3f-4a1b-9d6e-0f5a1e7c2b11", "00000000:00:06.0", "nvidia1",
		"tenant-b", "vllm-llama3-1-8b-5c7d8f9b4-m7p2z", "vllm", 0.37, 0.3, 0.25},
}

// sample is the state of one GPU at an instant.
type sample struct {
	util, usedBytes, powerWatts, tempCelsius float64
}

// at returns the state of g at t: a smooth curve repeated every Period.
func (g gpu) at(t time.Time) sample {
	frac := float64(t.Unix()%int64(Period.Seconds())) / Period.Seconds()
	util := g.base + g.swing*math.Sin(2*math.Pi*(frac+g.phase))
	util = round(math.Min(1, math.Max(0, util)), 3)
	return sample{
		util:        util,
		usedBytes:   math.Round((2000 + util*14000) * 1024 * 1024),
		powerWatts:  round(30+util*40, 1),
		tempCelsius: math.Round(35 + util*30),
	}
}

func round(v float64, decimals int) float64 {
	p := math.Pow10(decimals)
	return math.Round(v*p) / p
}

// metric describes one exposed family; the order is the one of the real
// exporter (sorted by name).
type metric struct {
	name, help string
	value      func(sample) float64
}

var metrics = []metric{
	{"DCGM_FI_DEV_BOARD_POWER_WATTS", "Power draw (in W).", func(s sample) float64 { return s.powerWatts }},
	{"DCGM_FI_DEV_FB_FREE_BYTES", "Free framebuffer memory in bytes.", func(s sample) float64 { return framebufferBytes - s.usedBytes }},
	{"DCGM_FI_DEV_FB_USED_BYTES", "Used framebuffer memory in bytes.", func(s sample) float64 { return s.usedBytes }},
	{"DCGM_FI_DEV_GPU_TEMP_CELSIUS", "GPU temperature (in C).", func(s sample) float64 { return s.tempCelsius }},
	{"DCGM_FI_DEV_GPU_UTIL_RATIO", "GPU utilization as a ratio.", func(s sample) float64 { return s.util }},
}

// render writes the Prometheus text exposition of every GPU at t.
func render(t time.Time, hostname string) string {
	var b strings.Builder
	for _, m := range metrics {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", m.name, m.help, m.name)
		for _, g := range gpus {
			fmt.Fprintf(&b, `%s{gpu=%q,UUID=%q,pci_bus_id=%q,device=%q,modelName=%q,hostname=%q,DCGM_FI_SYSTEM_DRIVER_VERSION=%q,container=%q,namespace=%q,pod=%q} %s`+"\n",
				m.name, g.index, g.uuid, g.pciBusID, g.device, modelName, hostname, driverVersion, g.container, g.namespace, g.pod,
				strconv.FormatFloat(m.value(g.at(t)), 'f', -1, 64))
		}
	}
	return b.String()
}

// Handler serves /metrics and /healthz; now gives the instant the curve is
// read at and hostname the value of the hostname label.
func Handler(now func() time.Time, hostname string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(render(now(), hostname)))
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

// Serve listens on addr until ctx is cancelled.
func Serve(ctx context.Context, addr, hostname string) error {
	srv := &http.Server{Addr: addr, Handler: Handler(time.Now, hostname), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
