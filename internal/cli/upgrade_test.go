// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"io"
	"strings"
	"testing"

	"jazo.ai/platform/internal/config"
	"jazo.ai/platform/internal/installer"
)

// noCluster makes any attempt to reach the cluster fail the test.
func noCluster(t *testing.T) {
	t.Helper()
	prev := newUpgradeDeps
	newUpgradeDeps = func(*config.Config, io.Writer) installer.Deps {
		t.Fatal("the cluster was reached")
		return installer.Deps{}
	}
	t.Cleanup(func() { newUpgradeDeps = prev })
}

func TestUpgrade_refusesOtherVersion(t *testing.T) {
	h := newHarness(t)
	noCluster(t)
	_, errOut := h.fails("upgrade", "--to", "v0.3.0")
	want := "Erreur : ce binaire livre la version dev ; téléchargez le CLI v0.3.0 pour cette mise à niveau\nVoir « jazo upgrade --help ».\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func TestUpgrade_requiresInstalledCluster(t *testing.T) {
	h := newHarness(t)
	noCluster(t)
	// --to equal to the binary version passes the version check.
	_, errOut := h.fails("upgrade", "--to", "dev", "--cluster", "absent")
	if errOut != "Erreur : aucun cluster absent : lancez `jazo install`\n" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestUpgrade_usageErrors(t *testing.T) {
	h := newHarness(t)
	noCluster(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"upgrade", "v0.2.0"}, "Erreur : argument inattendu : v0.2.0\n"},
		{[]string{"upgrade", "--timeout", "bientôt"}, "Erreur : valeur invalide pour l'option --timeout : « bientôt »\n"},
		{[]string{"upgrade", "--force"}, "Erreur : option inconnue : --force\n"},
	} {
		_, errOut := h.fails(tc.args...)
		if !strings.HasPrefix(errOut, tc.want) || !strings.Contains(errOut, "Voir « jazo upgrade --help ».") {
			t.Errorf("jazo %s: stderr = %q", strings.Join(tc.args, " "), errOut)
		}
	}
}

func TestUpgrade_flags(t *testing.T) {
	cmd := newUpgradeCmd("v0.2.0")
	for name, def := range map[string]string{"to": "", "platform-core-dir": "", "timeout": "20m0s", "cluster": "jazo"} {
		f := cmd.Flags().Lookup(name)
		if f == nil || f.DefValue != def {
			t.Errorf("--%s = %+v, want default %q", name, f, def)
		}
	}
}
