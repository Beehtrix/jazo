// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package preflight verifies host prerequisites before `jazo install`.
package preflight

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/execx"
)

// Result is the outcome of one check.
type Result struct {
	Name string
	OK   bool
	Warn bool // with OK: the check passed with a warning; the preflight does not fail
	// RerunOK, on a failed check, says the failure is acceptable when the
	// cluster this install targets already exists.
	RerunOK bool
	Message string
	Fix     string
}

// Check runs one prerequisite verification.
type Check func(ctx context.Context) Result

// Checks returns the checks to run for cfg. listen is net.Listen in production
// and is injectable so tests can simulate busy ports. The cloud profile
// checks the provided cluster, DNS and registry instead of the host (CloudChecks).
func Checks(cfg *config.Config, r execx.Runner, listen func(network, addr string) (net.Listener, error)) []Check {
	if cfg.Profile == config.ProfileCloud {
		return CloudChecks(cfg, DefaultCloudEnv())
	}
	return checksWithClient(cfg, r, listen, &http.Client{Timeout: 5 * time.Second})
}

func checksWithClient(cfg *config.Config, r execx.Runner, listen func(network, addr string) (net.Listener, error), client *http.Client) []Check {
	info := newDockerInfo(r)
	checks := []Check{
		info.daemon,
		info.memory,
		info.arch,
		k3dVersion(r),
		portFree("port-http", cfg.Ports.HTTP, listen),
		portFree("port-https", cfg.Ports.HTTPS, listen),
		diskFree,
	}
	if cfg.AllowInternet {
		checks = append(checks, internet(client))
	} else {
		checks = append(checks, modelMirror)
	}
	return checks
}

// modelMirror fails when allowInternet is off: J1 has no model mirror yet, so
// the model could only come from an existing cache, which a fresh cluster lacks.
func modelMirror(context.Context) Result {
	return Result{
		Name:    "model-mirror",
		Message: "allowInternet est désactivé et aucun miroir n'est configuré en J1",
		Fix:     "activez allowInternet ou attendez le miroir (J4)",
	}
}

// RunAll runs every check and reports whether all of them passed.
func RunAll(ctx context.Context, checks []Check) (results []Result, ok bool) {
	ok = true
	for _, c := range checks {
		res := c(ctx)
		if !res.OK {
			ok = false
		}
		results = append(results, res)
	}
	return results, ok
}

// Render prints one line per result, plus the fix hint for failures and warnings.
func Render(w io.Writer, results []Result) {
	for _, res := range results {
		mark := "✔"
		switch {
		case !res.OK:
			mark = "✘"
		case res.Warn:
			mark = "!"
		}
		_, _ = fmt.Fprintf(w, "%s %-16s %s\n", mark, res.Name, res.Message)
		if (!res.OK || res.Warn) && res.Fix != "" {
			_, _ = fmt.Fprintf(w, "    → %s\n", res.Fix)
		}
	}
}

func internet(client *http.Client) Check {
	return func(ctx context.Context) Result {
		const url = "https://huggingface.co"
		fix := "Vérifiez votre connexion, ou désactivez allowInternet dans la configuration."
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		if err != nil {
			return Result{Name: "internet", Message: err.Error(), Fix: fix}
		}
		resp, err := client.Do(req)
		if err != nil {
			return Result{Name: "internet", Message: "huggingface.co injoignable : " + err.Error(), Fix: fix}
		}
		_ = resp.Body.Close()
		return Result{Name: "internet", OK: true, Message: "huggingface.co joignable"}
	}
}
