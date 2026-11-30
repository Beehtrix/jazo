// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/verify"
)

// verifyTimeout is the default of --timeout: the read checks of a healthy
// platform take a few seconds, the audit check up to its own wait.
const verifyTimeout = 3 * time.Minute

// verifyFullTimeout replaces verifyTimeout under --full when --timeout is
// not given: the round trip waits for the operator at each step.
const verifyFullTimeout = 6 * time.Minute

// verifyCheckMargin is what a check may take beyond the wait it is built on:
// the one of the audit check, the longest of the read checks, or those of
// the product operations of the round trip.
const verifyCheckMargin = 30 * time.Second

// verifyCleanupTimeout bounds the deletion of the temporary tenant of --full
// after a run that left it, on a context of its own.
const verifyCleanupTimeout = 2 * time.Minute

// verifyAuditWait is the wait of the audit check; a variable so tests
// shorten it.
var verifyAuditWait = verify.DefaultAuditWait

// errNotAcceptable is returned by jazo verify when the platform is refused:
// the verdict is already on stdout, nothing more is printed.
var errNotAcceptable = errors.New("plateforme non recevable")

// newVerifyHTTPClient builds the HTTP client of the checks; a variable so
// tests reach a simulated platform.
var newVerifyHTTPClient = verify.HTTPClient

func newVerifyCmd(version string) *cobra.Command {
	var o verifyOptions
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Vérifie qu'une plateforme installée est recevable (recette)",
		Long: `Vérifie qu'une plateforme installée est recevable (recette).

Joue une suite de contrôles depuis ce poste : état local, cluster, Flux,
certificats, opérateur, modèles, adresses publiques, connexion unique et
journal d'audit. Sans --full, rien n'est modifié sur la plateforme ; le seul
appel qui laisse une trace est une courte question au modèle, que le contrôle
audit retrouve ensuite dans le journal.

Avec --full, la commande joue en plus l'aller-retour d'un client : elle crée
un locataire temporaire verify-<suffixe> (quota de 10 000 jetons par mois) et
une clé, appelle le modèle avec cette clé, la révoque, vérifie que l'API la
refuse, puis supprime le locataire, y compris après un échec ou une
interruption (Ctrl-C). Les entrées d'audit de ce locataire restent dans le
journal : elles prouvent la recette. Un locataire verify-* laissé par une
vérification précédente est signalé avec la commande qui le supprime.

La commande rend le code 1 dès qu'un contrôle échoue. Les avertissements et
les contrôles ignorés ne refusent pas la plateforme.`,
		Args:          positional(),
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := runVerify(cmd, version, o)
			if err != nil && !errors.Is(err, errNotAcceptable) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Erreur : %v\n", err)
			}
			return err
		},
	}
	addClusterFlag(cmd, &o.cluster)
	fl := cmd.Flags()
	fl.StringVar(&o.model, "model", verify.DefaultModel, "modèle appelé par le contrôle api-chat")
	fl.BoolVar(&o.full, "full", false, "joue aussi l'aller-retour complet (locataire, clé et quota de test), puis supprime ce qu'il a créé")
	fl.StringVar(&o.report, "report", "", "écrit le rapport en JSON dans ce fichier")
	fl.DurationVar(&o.timeout, "timeout", verifyTimeout, "durée maximale de la vérification (6m par défaut avec --full)")
	return cmd
}

type verifyOptions struct {
	cluster, model, report string
	full                   bool
	timeout                time.Duration
}

func runVerify(cmd *cobra.Command, version string, o verifyOptions) error {
	switch {
	case o.timeout <= 0:
		return fmt.Errorf("valeur de --timeout invalide « %s » : durée positive attendue, par exemple 3m", o.timeout)
	case strings.TrimSpace(o.model) == "":
		return errors.New("valeur de --model invalide : nom de modèle attendu")
	}
	if o.report != "" {
		// Before any check: a run must not end on a report it cannot write.
		dir := filepath.Dir(o.report)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("--report : le dossier %s n'existe pas", dir)
		}
	}
	if o.full && !cmd.Flags().Changed("timeout") {
		o.timeout = verifyFullTimeout
	}
	st, err := loadState(o.cluster)
	if err != nil {
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()

	facts := &verify.Facts{}
	env := verify.Env{State: st, Model: o.model, Version: version, Facts: facts, AuditWait: verifyAuditWait}
	if raw, err := os.ReadFile(st.AdminKeyPath); err == nil {
		env.AdminKey = strings.TrimSpace(string(raw)) // absent: the state check says so
	}
	if env.HTTP, err = newVerifyHTTPClient(st.CACertPath); err != nil {
		_, _ = fmt.Fprintf(errOut, "Avertissement : %v ; seules les autorités du système sont retenues\n", err)
		if env.HTTP, err = newVerifyHTTPClient(""); err != nil {
			return err
		}
	}
	env.Kube, env.KubeError = newKubeClient(st.Kubeconfig)
	if env.KubeError != nil {
		env.Kube = nil
	}

	// Ctrl-C ends the run, not the process: what --full created is deleted
	// first. A second one ends the process.
	signalled, release := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer release()
	context.AfterFunc(signalled, release)
	ctx, cancel := context.WithTimeout(signalled, o.timeout)
	defer cancel()
	journal := &lazyJournal{ctx: ctx, kubeconfig: st.Kubeconfig}
	defer journal.close()
	env.Audit = journal

	checks := verify.ReadChecks(env)
	perCheck := max(verifyAuditWait, verify.FluxWait) + verifyCheckMargin
	var api verify.ProductAPI // nil without a cluster: the round trip is skipped
	suffix := ""
	if o.full {
		if suffix, err = newVerifySuffix(); err != nil {
			return fmt.Errorf("tirage du nom du locataire temporaire : %w", err)
		}
		if env.Kube != nil {
			c, err := newProductClient(st.Kubeconfig)
			api = verifyProduct{c: c, err: err}
		}
		checks = append(checks, verify.RoundTripChecks(env, api, suffix)...)
		perCheck = max(perCheck, productTimeouts.TenantGone+verifyCheckMargin,
			productTimeouts.KeyGone+verify.RefusalWait+verifyCheckMargin)
	}
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	width := verify.NameWidth(names)
	_, _ = fmt.Fprintf(out, "Vérification de la plateforme « %s » (profil %s, domaine %s)\n\n", st.Name, st.Profile, st.Domain)

	report := verify.Report{
		Started: time.Now().UTC(), Cluster: st.Name, Profile: st.Profile, Domain: st.Domain,
		JazoVersion: version, PlatformCoreVersion: st.PlatformCoreVersion,
	}
	start := time.Now()
	report.Results = verify.Run(ctx, checks, perCheck, func(r verify.Result) {
		verify.PrintResult(out, r, width)
	})
	report.Seconds = time.Since(start).Round(time.Millisecond).Seconds()
	report.Interrupted = ctx.Err() != nil
	report.KubernetesVersion = facts.KubernetesVersion()
	if tenant := facts.TemporaryTenant(); tenant != "" {
		// The round trip did not see its tenant deleted: a failure, a delay
		// or an interruption. The context of the run may be over.
		cleanupVerify(out, api, st.Name, suffix, tenant, deletionFailed(report.Results))
	}

	_, _ = fmt.Fprintf(out, "\n%s\n", report.Summary())
	if o.report != "" {
		if err := report.WriteJSON(o.report); err != nil {
			return fmt.Errorf("écriture du rapport : %w", err)
		}
		_, _ = fmt.Fprintf(out, "Rapport écrit dans %s\n", o.report)
	}
	if report.OK() {
		_, _ = fmt.Fprintln(out, "Plateforme recevable.")
		return nil
	}
	var reasons []string
	if n := report.Failed(); n > 0 {
		reasons = append(reasons, fmt.Sprintf("%d contrôle(s) en échec", n))
	}
	switch {
	case signalled.Err() != nil:
		reasons = append(reasons, "vérification interrompue")
	case report.Interrupted:
		reasons = append(reasons, fmt.Sprintf("vérification interrompue après %s (--timeout)", o.timeout))
	}
	_, _ = fmt.Fprintf(out, "Plateforme non recevable : %s.\n", strings.Join(reasons, ", "))
	return errNotAcceptable
}

// deletionFailed reports whether the tenant-delete check ran and failed: the
// deletion was then tried within its own delay, and is not tried again.
func deletionFailed(results []verify.Result) bool {
	for _, r := range results {
		if r.Name == verify.TenantDeleteCheck {
			return r.Level == verify.LevelFail
		}
	}
	return false
}

// cleanupVerify deletes the temporary tenant a run of --full left, on a
// context of its own, unless the run already tried and failed; it names what
// remains with the command that deletes it. The command is printed before
// the deletion starts: a second Ctrl-C ends the process without a word.
func cleanupVerify(out io.Writer, api verify.ProductAPI, cluster, suffix, tenant string, tried bool) {
	remains := fmt.Sprintf("Le locataire %s reste sur la plateforme ; le supprimer : %s", tenant, verify.TenantDeleteCommand(cluster, tenant))
	if tried {
		_, _ = fmt.Fprintf(out, "\n%s\n", remains)
		return
	}
	_, _ = fmt.Fprintf(out, "\nNettoyage : suppression du locataire temporaire %s (au plus %s) ; si elle est interrompue : %s\n",
		tenant, durationText(verifyCleanupTimeout), verify.TenantDeleteCommand(cluster, tenant))
	ctx, cancel := context.WithTimeout(context.Background(), verifyCleanupTimeout)
	defer cancel()
	if err := verify.Cleanup(ctx, api, suffix); err != nil {
		_, _ = fmt.Fprintf(out, "Nettoyage impossible : %v\n%s\n", err, remains)
		return
	}
	_, _ = fmt.Fprintf(out, "Nettoyage : locataire %s supprimé\n", tenant)
}

// lazyJournal opens the audit journal of the cluster at the first reading,
// so a run whose audit check is skipped opens no port-forward, and keeps it
// open until close.
type lazyJournal struct {
	// ctx is the context of the run: the forward outlives the reading that
	// opened it.
	ctx        context.Context
	kubeconfig string

	mu      sync.Mutex
	journal auditJournal
	stop    func()
	closed  bool
}

func (l *lazyJournal) Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, errors.New("vérification terminée")
	}
	if l.journal == nil {
		// Unreadable lines of other calls are no concern of this run.
		j, stop, err := openAuditJournal(l.ctx, l.kubeconfig, io.Discard)
		if err != nil {
			return nil, err
		}
		l.journal, l.stop = j, stop
	}
	return l.journal.Query(ctx, f)
}

func (l *lazyJournal) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.stop != nil {
		l.stop()
		l.journal, l.stop = nil, nil
	}
}
