// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"

	"golang.org/x/mod/semver"

	"jazo.ai/platform/internal/execx"
)

// MinDockerMemoryBytes is the minimum memory the Docker VM must report.
// A Docker Desktop VM set to "8 GB" reports about 8.2e9 bytes, below 8 GiB,
// so the threshold is 7.5 GiB while the user-facing requirement stays 8 Go.
const MinDockerMemoryBytes int64 = 8053063680

const minK3dVersion = "v5.6.0"

type dockerInfoData struct {
	MemTotal      int64  `json:"MemTotal"`
	Architecture  string `json:"Architecture"`
	ServerVersion string `json:"ServerVersion"`
}

// dockerInfo runs `docker info` once and shares the outcome between checks.
type dockerInfo struct {
	once sync.Once
	r    execx.Runner
	data dockerInfoData
	err  error
}

func newDockerInfo(r execx.Runner) *dockerInfo { return &dockerInfo{r: r} }

func (d *dockerInfo) load(ctx context.Context) (dockerInfoData, error) {
	d.once.Do(func() {
		out, _, err := d.r.Run(ctx, "docker", "info", "--format", "{{json .}}")
		if err != nil {
			d.err = err
			return
		}
		d.err = json.Unmarshal([]byte(out), &d.data)
	})
	return d.data, d.err
}

const startDockerFix = "Démarrez Docker : open -a Docker (puis attendez qu'il soit prêt)."

func (d *dockerInfo) daemon(ctx context.Context) Result {
	data, err := d.load(ctx)
	if err != nil {
		return Result{Name: "docker-daemon", Message: "Docker ne répond pas : " + err.Error(), Fix: startDockerFix}
	}
	return Result{Name: "docker-daemon", OK: true, Message: "Docker " + data.ServerVersion}
}

func (d *dockerInfo) memory(ctx context.Context) Result {
	data, err := d.load(ctx)
	if err != nil {
		return Result{Name: "docker-memory", Message: "mémoire Docker illisible", Fix: startDockerFix}
	}
	gib := float64(data.MemTotal) / (1 << 30)
	if data.MemTotal < MinDockerMemoryBytes {
		return Result{
			Name:    "docker-memory",
			Message: fmt.Sprintf("%.1f Gio alloués à Docker (8 Go requis)", gib),
			Fix:     "Docker Desktop → Settings → Resources → Memory ≥ 8 Go",
		}
	}
	return Result{Name: "docker-memory", OK: true, Message: fmt.Sprintf("%.1f Gio alloués à Docker", gib)}
}

func (d *dockerInfo) arch(ctx context.Context) Result {
	data, err := d.load(ctx)
	if err != nil {
		return Result{Name: "docker-arch", Message: "architecture Docker illisible", Fix: startDockerFix}
	}
	return Result{Name: "docker-arch", OK: true, Message: "architecture " + data.Architecture}
}

var k3dVersionRe = regexp.MustCompile(`v\d+\.\d+\.\d+`)

func k3dVersion(r execx.Runner) Check {
	return func(ctx context.Context) Result {
		fix := "Installez ou mettez à jour k3d ≥ 5.6.0 : brew install k3d"
		out, _, err := r.Run(ctx, "k3d", "version")
		if err != nil {
			return Result{Name: "k3d-version", Message: "k3d introuvable : " + err.Error(), Fix: fix}
		}
		v := k3dVersionRe.FindString(out)
		if v == "" {
			return Result{Name: "k3d-version", Message: "version k3d non reconnue", Fix: fix}
		}
		if semver.Compare(v, minK3dVersion) < 0 {
			return Result{Name: "k3d-version", Message: "k3d " + v + " trop ancien (≥ 5.6.0 requis)", Fix: fix}
		}
		return Result{Name: "k3d-version", OK: true, Message: "k3d " + v}
	}
}
