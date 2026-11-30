// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package main

import (
	"io"
	"strings"
	"testing"
)

func TestParseArgs_loopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8787", ":8787", "localhost:8787", "192.168.1.10:8787", "[::1]:8787", "[::]:8787", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:x", "example.com:8787"} {
		if _, err := parseArgs([]string{"--bind-address=" + addr}, io.Discard); err == nil {
			t.Errorf("--bind-address=%s accepted", addr)
		}
		if _, err := parseArgs([]string{"--issuer-address=" + addr}, io.Discard); err == nil {
			t.Errorf("--issuer-address=%s accepted", addr)
		}
	}
	c, err := parseArgs([]string{"--bind-address=127.0.0.1:9787", "--issuer-address=127.0.0.2:9788", "--token-lifetime=20s", "--fail=loki,prometheus"}, io.Discard)
	if err != nil || c.bind != "127.0.0.1:9787" || c.issuer != "127.0.0.2:9788" || c.lifetime.String() != "20s" || strings.Join(c.fail, ",") != "loki,prometheus" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestParseArgs_refusals(t *testing.T) {
	for _, args := range [][]string{
		{"--fail=grafana"}, {"--token-lifetime=0s"}, {"--token-lifetime=48h"},
		{"--bind-address=127.0.0.1:8788", "--issuer-address=127.0.0.1:8788"}, {"extra"},
	} {
		if _, err := parseArgs(args, io.Discard); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
