// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package verify is the acceptance run of an installed platform (jazo
// verify, ADR 0014): an ordered list of checks, each bounded in time and
// independent of the others, and the report they produce. It belongs to the
// open part of the product.
package verify

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Level is the outcome of a check.
type Level string

// Outcomes of a check. Only LevelFail makes a platform not acceptable.
const (
	LevelOK   Level = "ok"
	LevelWarn Level = "warn"
	LevelFail Level = "fail"
	LevelSkip Level = "skip"
)

// Result is what one check found. Detail states the finding, Fix the
// correction to apply when the level is not LevelOK; both are French text
// shown to the administrator and must hold no secret.
type Result struct {
	Name    string  `json:"name"`
	Level   Level   `json:"level"`
	Detail  string  `json:"detail"`
	Fix     string  `json:"fix,omitempty"`
	Seconds float64 `json:"seconds"`
}

// Check is one named verification. Run must honour its context; Name is
// English kebab-case and stable, as reports are compared between runs.
type Check struct {
	Name string
	Run  func(ctx context.Context) Result
}

// Run executes the checks in order and returns one result per check. Each
// check gets at most perCheck: one that overruns fails with the delay in its
// detail, even when it ignores its context (its goroutine is then abandoned).
// A failure or a panic never stops the following checks. Once ctx is done,
// the check in flight and those not yet started are LevelSkip: an
// interruption is not a finding. Run sets Name and Seconds itself and calls
// progress, when not nil, after each check.
func Run(ctx context.Context, checks []Check, perCheck time.Duration, progress func(Result)) []Result {
	results := make([]Result, 0, len(checks))
	for _, c := range checks {
		start := time.Now()
		var r Result
		if ctx.Err() != nil {
			r = interrupted()
		} else {
			r = runOne(ctx, c, perCheck)
		}
		r.Name = c.Name
		r.Seconds = math.Round(time.Since(start).Seconds()*1000) / 1000
		results = append(results, r)
		if progress != nil {
			progress(r)
		}
	}
	return results
}

func interrupted() Result {
	return Result{Level: LevelSkip, Detail: "interrompu avant la fin de la vérification"}
}

// runOne runs c under its own deadline and recovers its panic.
func runOne(ctx context.Context, c Check, perCheck time.Duration) Result {
	cctx, cancel := context.WithTimeout(ctx, perCheck)
	defer cancel()

	done := make(chan Result, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- Result{Level: LevelFail, Detail: fmt.Sprintf("erreur interne du contrôle : %v", p), Fix: "signaler cette erreur avec le rapport de jazo verify"}
			}
		}()
		done <- c.Run(cctx)
	}()

	var r Result
	finished := false
	select {
	case r = <-done:
		finished = true
	case <-cctx.Done():
		// Both may be ready at once: a result already delivered counts.
		select {
		case r = <-done:
			finished = true
		default:
		}
	}
	// A check that failed because its context ended reports that cause, not
	// whatever error text the cancelled call returned.
	if !finished || (r.Level == LevelFail && cctx.Err() != nil) {
		if ctx.Err() != nil {
			return interrupted()
		}
		return Result{
			Level:  LevelFail,
			Detail: fmt.Sprintf("délai de %s dépassé", perCheck),
			Fix:    "relancer jazo verify ; si le délai est encore dépassé, lire jazo status",
		}
	}
	switch r.Level {
	case LevelOK, LevelWarn, LevelFail, LevelSkip:
	default:
		return Result{Level: LevelFail, Detail: "le contrôle n'a rendu aucun résultat", Fix: "signaler cette erreur avec le rapport de jazo verify"}
	}
	return r
}

// keyShape is anything written like a key of the gateway. The gateway names
// the key it refuses by its last characters (sk-...AbCd), which no exact
// value matches.
var keyShape = regexp.MustCompile(`\bsk-[A-Za-z0-9._-]+`)

// Redact returns s with every non-empty secret replaced by "***", then
// anything shaped like a key of the gateway, whole or abbreviated. Longer
// secrets go first, so one that contains another leaves no remainder.
func Redact(s string, secrets ...string) string {
	sorted := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			sorted = append(sorted, secret)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, secret := range sorted {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return keyShape.ReplaceAllString(s, "***")
}
