// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"jazo.ai/platform/internal/audit"
	"jazo.ai/platform/internal/kube"
)

// auditJournal is what jazo audit needs from the journal; *audit.Client
// implements it.
type auditJournal interface {
	Query(ctx context.Context, f audit.Filter) ([]audit.Entry, error)
	Erase(ctx context.Context, tenant string, from, to time.Time) error
	Erasures(ctx context.Context) ([]audit.Erasure, error)
	Flush(ctx context.Context) error
}

// openAuditJournal opens a port-forward to the Loki pod of the cluster of
// kubeconfig and returns the journal behind it and the function closing the
// forward. Warnings (undecodable lines) go to warn. It is a variable so tests
// can inject a simulated journal.
var openAuditJournal = func(ctx context.Context, kubeconfig string, warn io.Writer) (auditJournal, func(), error) {
	kc, err := newKubeClient(kubeconfig)
	if err != nil {
		return nil, nil, fmt.Errorf("connexion au cluster : %w", err)
	}
	base, stop, err := kc.PortForward(ctx, audit.LokiNamespace, audit.LokiSelector, audit.LokiPort)
	if errors.Is(err, kube.ErrNoReadyPod) {
		return nil, nil, fmt.Errorf("aucun pod Loki prêt dans %s : le journal d'audit est-il installé ? (jazo status)", audit.LokiNamespace)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("accès à Loki : %w", err)
	}
	return &audit.Client{
		BaseURL: base,
		HTTP:    &http.Client{Timeout: time.Minute},
		OnUndecodable: func(n int) {
			_, _ = fmt.Fprintf(warn, "Avertissement : %d ligne(s) du journal illisible(s), ignorée(s)\n", n)
		},
	}, stop, nil
}

func newAuditCmd() *cobra.Command {
	var name, output, until string
	var since time.Duration
	var f audit.Filter
	cmd := productCmd("audit", "Consulte le journal d'audit des appels à l'API (administrateur de la plateforme)", positional(),
		func(cmd *cobra.Command, _ []string) error {
			filter, err := auditFilter(f, since, until, time.Now())
			if err != nil {
				return err
			}
			if output != "table" && output != "json" {
				return fmt.Errorf("valeur de -o invalide « %s » : table ou json attendu", output)
			}
			st, err := loadState(name)
			if err != nil {
				return err
			}
			j, stop, err := openAuditJournal(cmd.Context(), st.Kubeconfig, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer stop()
			entries, err := j.Query(cmd.Context(), filter)
			if err != nil {
				return err
			}
			return printEntries(cmd.OutOrStdout(), output, entries)
		})
	addClusterFlag(cmd, &name)
	fl := cmd.Flags()
	fl.StringVar(&f.Tenant, "tenant", "", "locataire (ou _platform pour les appels sans équipe)")
	fl.StringVar(&f.Model, "model", "", "modèle demandé")
	fl.StringVar(&f.Status, "status", "", "success ou failure")
	fl.StringVar(&f.EndUser, "end-user", "", "identifiant de l'utilisateur final")
	fl.DurationVar(&since, "since", time.Hour, "durée de la période, par exemple 1h ou 30m")
	fl.StringVar(&until, "until", "", "fin de la période, date RFC 3339 (par défaut : maintenant)")
	fl.IntVar(&f.Limit, "limit", audit.DefaultLimit, fmt.Sprintf("nombre d'entrées, de 1 à %d", audit.MaxLimit))
	fl.StringVarP(&output, "output", "o", "table", "format : table ou json")
	cmd.AddCommand(newAuditEraseCmd(), newAuditErasuresCmd())
	return cmd
}

// auditFilter completes the filter of the flags with the period and checks
// it: the LogQL query is built, and so every value validated, before any
// connection.
func auditFilter(f audit.Filter, since time.Duration, until string, now time.Time) (audit.Filter, error) {
	if f.Limit < 1 {
		return f, fmt.Errorf("valeur de --limit invalide « %d » : de 1 à %d", f.Limit, audit.MaxLimit)
	}
	if since <= 0 {
		return f, fmt.Errorf("valeur de --since invalide « %s » : durée positive attendue, par exemple 1h ou 30m", since)
	}
	f.Until = now
	if until != "" {
		t, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return f, fmt.Errorf("valeur de --until invalide « %s » : date RFC 3339 attendue, par exemple 2026-11-12T10:00:00Z", until)
		}
		f.Until = t
	}
	f.Since = f.Until.Add(-since)
	if _, err := f.LogQL(); err != nil {
		return f, err
	}
	return f, nil
}

// printEntries writes the entries, newest first, as a table or as the JSON
// array of the entries.
func printEntries(out io.Writer, format string, entries []audit.Entry) error {
	if format == "json" {
		if entries == nil {
			entries = []audit.Entry{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		_, _ = fmt.Fprintln(out, "Aucune entrée sur la période.")
		return nil
	}
	t := newTable(out, "HORODATAGE", "LOCATAIRE", "CLÉ", "MODÈLE", "JETONS", "LATENCE", "STATUT", "UTILISATEUR")
	for _, e := range entries {
		t.row(e.Time.UTC().Format(time.RFC3339), visible(e.Tenant), visible(orDash(e.Key)), visible(orDash(e.Model)),
			fmt.Sprintf("%d/%d", e.PromptTokens, e.CompletionTokens), fmt.Sprintf("%d ms", e.LatencyMS),
			visible(statusText(e)), visible(orDash(e.EndUser)))
	}
	t.flush()
	return nil
}

// visible returns s, or s quoted with its non-graphic characters escaped
// when it holds one: the values come from API callers, and a control
// character (ESC, newline...) would run a terminal sequence or break the
// table in the terminal of the administrator.
func visible(s string) string {
	if !utf8.ValidString(s) {
		return strconv.QuoteToGraphic(s)
	}
	for _, r := range s {
		if !unicode.IsGraphic(r) {
			return strconv.QuoteToGraphic(s)
		}
	}
	return s
}

// statusText renders the status of an entry: "succès", or "échec" and the
// error code.
func statusText(e audit.Entry) string {
	switch {
	case e.Status == audit.StatusSuccess:
		return "succès"
	case e.Status == audit.StatusFailure && e.ErrorCode != "":
		return "échec " + e.ErrorCode
	case e.Status == audit.StatusFailure:
		return "échec"
	}
	return orDash(e.Status)
}

func newAuditEraseCmd() *cobra.Command {
	var name, tenant string
	var yes bool
	cmd := productCmd("erase", "Efface du journal d'audit toutes les entrées d'un locataire", positional(),
		func(cmd *cobra.Command, _ []string) error {
			if tenant == "" {
				return errors.New("option obligatoire manquante : --tenant")
			}
			if _, err := (audit.Filter{Tenant: tenant}).LogQL(); err != nil {
				return err
			}
			st, err := loadState(name)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !yes {
				_, _ = fmt.Fprintf(out, "Effacer du journal d'audit toutes les entrées du locataire « %s » ? Tapez son nom pour confirmer : ", tenant)
				ok, err := typedConfirmation(cmd, tenant)
				if err != nil {
					_, _ = fmt.Fprintln(out)
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "Effacement annulé.")
					return nil
				}
			}
			j, stop, err := openAuditJournal(cmd.Context(), st.Kubeconfig, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer stop()
			// From the origin to the clock of Loki (a zero end): a local
			// clock ahead of it would make Loki refuse the request.
			if err := j.Erase(cmd.Context(), tenant, time.Unix(0, 0), time.Time{}); err != nil {
				return err
			}
			// Then the forced write of the chunks in memory, so that the
			// compactor sees every entry older than the request when it
			// processes it (once). A flush before the request would leave in
			// memory the entries received in between. Running the command
			// again is harmless: a second request, a second flush.
			if err := j.Flush(cmd.Context()); err != nil {
				return fmt.Errorf("la demande d'effacement de « %s » est enregistrée, mais l'écriture forcée des entrées récentes a échoué (%w) : "+
					"relancez la commande, sans quoi les entrées des dernières heures resteraient sur le disque", tenant, err)
			}
			_, _ = fmt.Fprintf(out, "Effacement demandé pour « %s ». Les entrées disparaissent des consultations en quelques minutes "+
				"et du disque en quelques heures.\n", tenant)
			return nil
		})
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVar(&tenant, "tenant", "", "locataire dont les entrées sont effacées (ou _platform)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "efface sans demander de confirmation")
	return cmd
}

func newAuditErasuresCmd() *cobra.Command {
	var name, output string
	cmd := productCmd("erasures", "Liste les demandes d'effacement du journal d'audit (administrateur de la plateforme)", positional(),
		func(cmd *cobra.Command, _ []string) error {
			if output != "table" && output != "json" {
				return fmt.Errorf("valeur de -o invalide « %s » : table ou json attendu", output)
			}
			st, err := loadState(name)
			if err != nil {
				return err
			}
			j, stop, err := openAuditJournal(cmd.Context(), st.Kubeconfig, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer stop()
			list, err := j.Erasures(cmd.Context())
			if err != nil {
				return err
			}
			return printErasures(cmd.OutOrStdout(), output, list)
		})
	addClusterFlag(cmd, &name)
	cmd.Flags().StringVarP(&output, "output", "o", "table", "format : table ou json")
	return cmd
}

// foreignTenant is how the table names a request that jazo audit erase did
// not write: nobody asked for it through JAZO, and Loki has no authentication.
const foreignTenant = "(hors JAZO)"

// printErasures writes the requests, newest first, as a table or as a JSON
// array (an empty tenant for a request that is not JAZO's).
func printErasures(out io.Writer, format string, list []audit.Erasure) error {
	if format == "json" {
		type item struct {
			Tenant    string    `json:"tenant"`
			From      time.Time `json:"from"`
			To        time.Time `json:"to"`
			CreatedAt time.Time `json:"createdAt"`
			Status    string    `json:"status"`
		}
		items := make([]item, 0, len(list))
		for _, e := range list {
			items = append(items, item{e.Tenant, e.From.UTC(), e.To.UTC(), e.CreatedAt.UTC(), e.Status})
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(out, "Aucune demande d'effacement.")
		return nil
	}
	t := newTable(out, "DEMANDÉE LE", "LOCATAIRE", "DÉBUT", "FIN", "STATUT")
	for _, e := range list {
		tenant := foreignTenant
		if e.Tenant != "" {
			tenant = visible(e.Tenant)
		}
		from := "origine"
		if e.From.Unix() > 0 {
			from = e.From.UTC().Format(time.RFC3339)
		}
		t.row(e.CreatedAt.UTC().Format(time.RFC3339), tenant, from, e.To.UTC().Format(time.RFC3339), erasureStatusText(e.Status))
	}
	t.flush()
	return nil
}

// erasureStatusText renders the status of a delete request.
func erasureStatusText(s string) string {
	switch s {
	case "received":
		return "reçue"
	case "processed":
		return "traitée"
	}
	if pct, ok := strings.CutSuffix(s, "% Complete"); ok {
		return pct + " % effectuée"
	}
	return "inconnu"
}

// typedConfirmation reads one answer line on stdin: the expected text
// confirms. A stdin closed before any answer is an error.
func typedConfirmation(cmd *cobra.Command, want string) (bool, error) {
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return false, errors.New("confirmation impossible : ajoutez --yes")
	}
	return strings.TrimSpace(line) == want, nil
}
