// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package cli

// Helpers shared by the tenant, key, model and status commands: cluster
// client resolution, error reporting, tables and condition rendering.

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"jazo.ai/platform/api/v1alpha1"
	"jazo.ai/platform/internal/product"
	"jazo.ai/platform/internal/state"
)

const operatorLogsHint = "consultez `kubectl -n jazo-product logs deploy/jazo-operator`"

// timeouts bounds the waits of the product commands.
type timeouts struct {
	TenantReady, TenantGone, KeySecret, KeyGone, ModelReady, ModelGone time.Duration
}

// productTimeouts and newProductClient are variables so tests can shorten
// the waits and inject the fake client.
var (
	productTimeouts = timeouts{
		TenantReady: 60 * time.Second,
		TenantGone:  2 * time.Minute,
		KeySecret:   60 * time.Second,
		KeyGone:     60 * time.Second,
		ModelReady:  60 * time.Second,
		ModelGone:   2 * time.Minute,
	}
	newProductClient = product.New
)

// loadState reads the state of the named cluster.
func loadState(name string) (*state.Cluster, error) {
	st, err := state.Load(name)
	if err != nil {
		return nil, fmt.Errorf("aucune installation « %s » trouvée (lancez « jazo install ») : %w", name, err)
	}
	return st, nil
}

// productClient builds the product client of the named cluster.
func productClient(name string) (*product.Client, error) {
	st, err := loadState(name)
	if err != nil {
		return nil, err
	}
	c, err := newProductClient(st.Kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("connexion au cluster : %w", err)
	}
	return c, nil
}

// errNotInstalled replaces the API errors of a cluster without the product CRDs.
var errNotInstalled = errors.New("les ressources jazo.ai/v1alpha1 sont absentes du cluster : relancez « jazo install » avec cette version de jazo")

// reportErrors wraps a RunE so that its error is printed in French on stderr
// (the commands set SilenceErrors).
func reportErrors(run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if err := run(cmd, args); err != nil {
			if product.NotInstalled(err) {
				err = errNotInstalled
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Erreur : %v\n", err)
			return err
		}
		return nil
	}
}

// productCmd builds a leaf command with the shared conventions.
func productCmd(use, short string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: args, SilenceErrors: true, RunE: reportErrors(run)}
}

// addClusterFlag adds --cluster, the cluster of the state directory.
func addClusterFlag(cmd *cobra.Command, name *string) {
	cmd.Flags().StringVar(name, "cluster", "jazo", "nom du cluster")
}

// usageError prints a command-line error in French with a hint to the help
// of cmd, for commands that silence cobra's own error printing, and returns it.
func usageError(cmd *cobra.Command, err error) error {
	if cmd.SilenceErrors {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Erreur : %v\nVoir « %s --help ».\n", err, cmd.CommandPath())
	}
	return err
}

// positional accepts exactly the named positional arguments and reports a
// missing or extra one in French.
func positional(names ...string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		switch {
		case len(args) < len(names):
			return usageError(cmd, fmt.Errorf("argument manquant : <%s>", names[len(args)]))
		case len(args) > len(names):
			return usageError(cmd, fmt.Errorf("argument inattendu : %s", args[len(names)]))
		}
		return nil
	}
}

var (
	unknownFlag      = regexp.MustCompile(`^unknown flag: (--\S+)$`)
	unknownShorthand = regexp.MustCompile(`^unknown shorthand flag: '(.)' in `)
	flagNeedsValue   = regexp.MustCompile(`^flag needs an argument: (?:'(.)' in -.|(--\S+))$`)
	flagBadValue     = regexp.MustCompile(`^invalid argument "(.*)" for "(?:-., )?(--\S+)" flag`)
)

// flagError translates the flag parsing errors of pflag; it is the flag
// error function of the root command, inherited by every command.
func flagError(cmd *cobra.Command, err error) error {
	msg := err.Error()
	switch {
	case unknownFlag.MatchString(msg):
		err = fmt.Errorf("option inconnue : %s", unknownFlag.FindStringSubmatch(msg)[1])
	case unknownShorthand.MatchString(msg):
		err = fmt.Errorf("option inconnue : -%s", unknownShorthand.FindStringSubmatch(msg)[1])
	case flagNeedsValue.MatchString(msg):
		m := flagNeedsValue.FindStringSubmatch(msg)
		name := m[2]
		if m[1] != "" {
			name = "-" + m[1]
		}
		err = fmt.Errorf("valeur manquante pour l'option %s", name)
	case flagBadValue.MatchString(msg):
		m := flagBadValue.FindStringSubmatch(msg)
		err = fmt.Errorf("valeur invalide pour l'option %s : « %s »", m[2], m[1])
	}
	return usageError(cmd, err)
}

// table writes aligned columns.
type table struct{ tw *tabwriter.Writer }

func newTable(w io.Writer, headers ...string) *table {
	t := &table{tw: tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)}
	t.row(headers...)
	return t
}

func (t *table) row(cells ...string) { _, _ = fmt.Fprintln(t.tw, strings.Join(cells, "\t")) }

func (t *table) flush() { _ = t.tw.Flush() }

// orDash returns s, or "-" when empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// readyText renders the Ready condition: "oui", "non (<raison>)" or "non".
func readyText(conds []metav1.Condition) string {
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionReady)
	switch {
	case c != nil && c.Status == metav1.ConditionTrue:
		return "oui"
	case c != nil && c.Reason != "":
		return "non (" + c.Reason + ")"
	}
	return "non"
}

// notReadyReason explains a Ready condition that is not True.
func notReadyReason(conds []metav1.Condition) string {
	c := meta.FindStatusCondition(conds, v1alpha1.ConditionReady)
	switch {
	case c == nil:
		return "condition Ready absente"
	case c.Message == "":
		return c.Reason
	}
	return c.Reason + " : " + c.Message
}

// quotaText renders a monthly token quota, 0 meaning none.
func quotaText(q int64) string {
	if q == 0 {
		return "illimité"
	}
	return fmt.Sprint(q)
}

// quotaExceeded reports whether the tenant is blocked by its token quota.
func quotaExceeded(t *v1alpha1.Tenant) bool {
	return meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionQuotaExceeded)
}

// replicasText renders "<ready>/<min>" or "<ready>/<min>-<max>".
func replicasText(md *v1alpha1.ModelDeployment) string {
	a := md.Spec.Autoscaling
	if a.MaxReplicas == 0 || a.MaxReplicas == a.MinReplicas {
		return fmt.Sprintf("%d/%d", md.Status.ReadyReplicas, a.MinReplicas)
	}
	return fmt.Sprintf("%d/%d-%d", md.Status.ReadyReplicas, a.MinReplicas, a.MaxReplicas)
}

// aliasConflict returns the message of a True AliasConflict condition.
func aliasConflict(md *v1alpha1.ModelDeployment) (string, bool) {
	c := meta.FindStatusCondition(md.Status.Conditions, v1alpha1.ConditionAliasConflict)
	if c == nil || c.Status != metav1.ConditionTrue {
		return "", false
	}
	return c.Message, true
}

func yesNo(b bool) string {
	if b {
		return "oui"
	}
	return "non"
}

// checkName validates a name that becomes part of a Kubernetes object name.
func checkName(what, name, objectName string) error {
	if errs := validation.IsDNS1123Label(objectName); len(errs) > 0 {
		return fmt.Errorf("nom %s invalide « %s » : %s", what, name, errs[0])
	}
	return nil
}

// durationText renders a timeout for messages: "2 min", "50ms".
func durationText(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d min", d/time.Minute)
	}
	return d.String()
}

// waitError explains a failed wait for readiness: the time waited, the
// reason when the object is not ready and the operator logs hint; else err.
func waitError(err error, what string, timeout time.Duration, conds []metav1.Condition) error {
	if errors.Is(err, product.ErrTimeout) {
		return fmt.Errorf("%s après %s : %s ; %s", what, durationText(timeout), notReadyReason(conds), operatorLogsHint)
	}
	return err
}

// goneError explains a failed wait for a deletion.
func goneError(err error, what string, timeout time.Duration, finalizer string) error {
	if errors.Is(err, product.ErrTimeout) {
		return fmt.Errorf("%s existe encore après %s (finalizer %s) ; %s", what, durationText(timeout), finalizer, operatorLogsHint)
	}
	return err
}
