// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package api

import (
	"strconv"
	"strings"
)

// Equivalent is returned by every write under the key "equivalent": the
// `jazo` command a person could have typed instead, for the console to
// display for copy-paste. It is empty when the CLI has no such command.
type Equivalent struct {
	CLI string `json:"cli,omitempty"`
}

// shq quotes s as ONE POSIX shell word: single quotes, and a `'` inside
// becomes `'\”`. Nothing is interpreted by the shell inside single quotes
// (no expansion, no newline splitting), so a hostile value stays a value.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// cliLine builds a `jazo …` command line. Fixed words (command and flag
// names) are bare; every value goes through shq, and only through it.
//
// Quoting protects against the shell, not against the CLI's own parser: the
// positionals and the comma join of --models rely on names validated upstream
// (DNS labels, catalogue names and served model names: never a leading `-`, a
// comma or a quote). There is deliberately no `--` before the positionals.
type cliLine struct{ words []string }

func newCLILine(fixed ...string) *cliLine {
	return &cliLine{words: append([]string{"jazo"}, fixed...)}
}

// arg adds a positional value.
func (c *cliLine) arg(v string) *cliLine {
	c.words = append(c.words, shq(v))
	return c
}

// flag adds --name <value>.
func (c *cliLine) flag(name, v string) *cliLine {
	c.words = append(c.words, name, shq(v))
	return c
}

// switchOn adds a flag without value.
func (c *cliLine) switchOn(name string) *cliLine {
	c.words = append(c.words, name)
	return c
}

func (c *cliLine) equivalent() Equivalent { return Equivalent{CLI: strings.Join(c.words, " ")} }

func itoa[T ~int | ~int32 | ~int64](n T) string { return strconv.FormatInt(int64(n), 10) }

// equivTenantCreate is `jazo tenant create`. The CLI has --display-name,
// --token-quota, --gpu-quota and --models for every field of the body.
func equivTenantCreate(b tenantCreateBody) Equivalent {
	c := newCLILine("tenant", "create").arg(b.Name)
	if b.DisplayName != "" {
		c.flag("--display-name", b.DisplayName)
	}
	if b.TokenQuotaPerMonth != 0 {
		c.flag("--token-quota", itoa(b.TokenQuotaPerMonth))
	}
	if b.GPUQuota != "" {
		c.flag("--gpu-quota", b.GPUQuota)
	}
	if len(b.AllowedModels) > 0 {
		c.flag("--models", strings.Join(b.AllowedModels, ","))
	}
	return c.equivalent()
}

// equivTenantDelete is `jazo tenant delete --yes` (the API has already
// received the confirmation; default and chat are refused, so no --force).
func equivTenantDelete(name string) Equivalent {
	return newCLILine("tenant", "delete").arg(name).switchOn("--yes").equivalent()
}

// equivModelDeploy is `jazo model deploy`: --tenant or --shared, --name,
// --gpu-fraction or --gpu-count, --min, --max.
func equivModelDeploy(model, name, tenant string, gpuFraction string, gpuCount, minR, maxR int32) Equivalent {
	c := newCLILine("model", "deploy").arg(model).flag("--name", name)
	if tenant != "" {
		c.flag("--tenant", tenant)
	} else {
		c.switchOn("--shared")
	}
	if gpuFraction != "" {
		c.flag("--gpu-fraction", gpuFraction)
	}
	if gpuCount != 0 {
		c.flag("--gpu-count", itoa(gpuCount))
	}
	c.flag("--min", itoa(minR)).flag("--max", itoa(maxR))
	return c.equivalent()
}

// equivModelDelete is `jazo model delete`.
func equivModelDelete(name, tenant string) Equivalent {
	c := newCLILine("model", "delete").arg(name)
	if tenant != "" {
		c.flag("--tenant", tenant)
	} else {
		c.switchOn("--shared")
	}
	return c.equivalent()
}

// equivKeyCreate is `jazo key create`: the CLI prints the value of the key
// once, as the API does; the equivalent never carries it.
func equivKeyCreate(name, tenant string) Equivalent {
	return newCLILine("key", "create").arg(name).flag("--tenant", tenant).equivalent()
}

// equivKeyRevoke is `jazo key revoke`.
func equivKeyRevoke(name, tenant string) Equivalent {
	return newCLILine("key", "revoke").arg(name).flag("--tenant", tenant).equivalent()
}
