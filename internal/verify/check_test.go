// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"context"
	"strings"
	"testing"
	"time"
)

func ok(detail string) func(context.Context) Result {
	return func(context.Context) Result { return Result{Level: LevelOK, Detail: detail} }
}

func TestRun_continuesAfterFailure(t *testing.T) {
	var seen []string
	got := Run(context.Background(), []Check{
		{Name: "first", Run: func(context.Context) Result { return Result{Level: LevelFail, Detail: "cassé", Fix: "réparer"} }},
		{Name: "second", Run: ok("bien")},
	}, time.Second, func(r Result) { seen = append(seen, r.Name) })

	if len(got) != 2 {
		t.Fatalf("results = %d, want 2", len(got))
	}
	if got[0].Name != "first" || got[0].Level != LevelFail || got[0].Fix != "réparer" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Name != "second" || got[1].Level != LevelOK || got[1].Detail != "bien" {
		t.Errorf("second = %+v", got[1])
	}
	if strings.Join(seen, ",") != "first,second" {
		t.Errorf("progress = %v, want first then second", seen)
	}
}

func TestRun_setsNameAndSeconds(t *testing.T) {
	got := Run(context.Background(), []Check{{Name: "named", Run: func(context.Context) Result {
		time.Sleep(20 * time.Millisecond)
		return Result{Name: "other", Level: LevelOK}
	}}}, time.Second, nil)
	if got[0].Name != "named" {
		t.Errorf("Name = %q, want the name of the check", got[0].Name)
	}
	if got[0].Seconds < 0.02 || got[0].Seconds > 0.9 {
		t.Errorf("Seconds = %v, want about 0.02", got[0].Seconds)
	}
}

func TestRun_boundsEachCheck(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	start := time.Now()
	got := Run(context.Background(), []Check{
		// Ignores its context: Run must not wait for it.
		{Name: "stuck", Run: func(context.Context) Result { <-release; return Result{Level: LevelOK} }},
		{Name: "after", Run: ok("")},
	}, 50*time.Millisecond, nil)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Run took %v, want about 50ms", d)
	}
	if got[0].Level != LevelFail || !strings.Contains(got[0].Detail, "délai") {
		t.Errorf("stuck = %+v, want a failure naming the delay", got[0])
	}
	if got[1].Level != LevelOK {
		t.Errorf("after = %+v, want ok", got[1])
	}
}

func TestRun_timeoutMessageWinsOverContextError(t *testing.T) {
	got := Run(context.Background(), []Check{{Name: "slow", Run: func(ctx context.Context) Result {
		<-ctx.Done()
		return Result{Level: LevelFail, Detail: ctx.Err().Error()}
	}}}, 30*time.Millisecond, nil)
	if got[0].Level != LevelFail || !strings.Contains(got[0].Detail, "délai") {
		t.Errorf("slow = %+v, want the delay message", got[0])
	}
}

func TestRun_panicBecomesFailure(t *testing.T) {
	got := Run(context.Background(), []Check{
		{Name: "boom", Run: func(context.Context) Result { panic("nil map") }},
		{Name: "after", Run: ok("")},
	}, time.Second, nil)
	if got[0].Level != LevelFail || !strings.Contains(got[0].Detail, "nil map") {
		t.Errorf("boom = %+v, want a failure carrying the panic", got[0])
	}
	if got[1].Level != LevelOK {
		t.Errorf("after = %+v, want ok", got[1])
	}
}

func TestRun_cancelSkipsRemaining(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ran := false
	got := Run(ctx, []Check{
		{Name: "first", Run: func(context.Context) Result { cancel(); return Result{Level: LevelOK} }},
		{Name: "second", Run: func(context.Context) Result { ran = true; return Result{Level: LevelOK} }},
		{Name: "third", Run: ok("")},
	}, time.Second, nil)
	if ran {
		t.Error("second ran after the cancellation")
	}
	if got[0].Level != LevelOK {
		t.Errorf("first = %+v, want ok (it finished)", got[0])
	}
	for _, r := range got[1:] {
		if r.Level != LevelSkip || !strings.Contains(r.Detail, "interrompu") {
			t.Errorf("%s = %+v, want skip « interrompu »", r.Name, r)
		}
	}
}

func TestRun_cancelDuringCheckIsSkipNotFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	got := Run(ctx, []Check{{Name: "running", Run: func(c context.Context) Result {
		cancel()
		<-c.Done()
		return Result{Level: LevelFail, Detail: c.Err().Error()}
	}}}, time.Second, nil)
	if got[0].Level != LevelSkip || !strings.Contains(got[0].Detail, "interrompu") {
		t.Errorf("running = %+v, want skip « interrompu »", got[0])
	}
}

func TestRun_emptyLevelIsFailure(t *testing.T) {
	got := Run(context.Background(), []Check{{Name: "silent", Run: func(context.Context) Result { return Result{} }}}, time.Second, nil)
	if got[0].Level != LevelFail {
		t.Errorf("silent = %+v, want a failure: a check that says nothing proves nothing", got[0])
	}
}

func TestRedact(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
		secrets        []string
	}{
		{"replaces every occurrence", "key sk-abc then sk-abc", "key *** then ***", []string{"sk-abc"}},
		{"ignores empty secrets", "nothing to hide", "nothing to hide", []string{"", ""}},
		{"longest first", "sk-abc-long and sk-abc", "*** and ***", []string{"sk-abc", "sk-abc-long"}},
		{"several secrets", "a=one b=two", "a=*** b=***", []string{"one", "two"}},
		{"no secrets", "plain", "plain", nil},
		{"abbreviated key of the gateway", "Received API Key = sk-...AbCd, Key Hash", "Received API Key = ***, Key Hash", []string{"sk-full-key-AbCd"}},
		{"key shape without a known secret", "refused sk-9f8e7d6c5b4a for model", "refused *** for model", nil},
		{"a word that only starts like a key", "task-1 and risk-free", "task-1 and risk-free", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Redact(tc.in, tc.secrets...); got != tc.want {
				t.Errorf("Redact = %q, want %q", got, tc.want)
			}
		})
	}
}
