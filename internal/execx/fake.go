// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package execx

import (
	"context"
	"fmt"
	"strings"
)

// FakeResponse is the canned result of a faked command.
type FakeResponse struct {
	Stdout string
	Stderr string
	Err    error
}

// Fake is a Runner for tests. Responses are keyed by name + " " + args joined by spaces.
type Fake struct {
	Calls     [][]string
	Responses map[string]FakeResponse
}

// Run records the call and returns the canned response, or an error for unknown commands.
func (f *Fake) Run(_ context.Context, name string, args ...string) (string, string, error) {
	f.Calls = append(f.Calls, append([]string{name}, args...))
	key := name + " " + strings.Join(args, " ")
	resp, ok := f.Responses[key]
	if !ok {
		return "", "", fmt.Errorf("execx.Fake: unexpected command %q", key)
	}
	return resp.Stdout, resp.Stderr, resp.Err
}
