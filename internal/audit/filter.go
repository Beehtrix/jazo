// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package audit

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLimit is the number of entries of a query without a limit.
	DefaultLimit = 100
	// MaxLimit is the highest limit of a query (Loki's default
	// max_entries_limit_per_query).
	MaxLimit = 5000
)

// StatusSuccess and StatusFailure are the statuses of an entry.
const (
	StatusSuccess = "success"
	StatusFailure = "failure"
)

// The values a filter accepts. None of them can hold a double quote, a
// backslash, a brace or a pipe: a valid value cannot change the LogQL
// selector or pipeline it is placed in.
var (
	tenantRE  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	modelRE   = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,128}$`)
	endUserRE = regexp.MustCompile(`^[^"\\{}|\s]{1,254}$`)
)

// Filter selects audit entries. The zero value selects the newest
// DefaultLimit entries of every tenant.
type Filter struct {
	// Tenant is a tenant name or PlatformTenant; Status is StatusSuccess or
	// StatusFailure. Both are Loki labels.
	Tenant, Status string
	// Model and EndUser filter on the fields of the entry.
	Model, EndUser string
	// Since and Until bound the period. A zero Until means now, a zero
	// Since one hour before Until.
	Since, Until time.Time
	// Limit is the number of entries, 1 to MaxLimit; 0 means DefaultLimit.
	Limit int
}

// LogQL validates the filter and returns its LogQL log query. Every value is
// checked against a closed pattern before it is placed in the query: an
// invalid value gives an error naming the jazo audit flag that carries it,
// in French, and no query.
func (f Filter) LogQL() (string, error) {
	if err := f.validate(); err != nil {
		return "", err
	}
	sel := []string{`service_name=` + strconv.Quote(ServiceName)}
	if f.Tenant != "" {
		sel = append(sel, `tenant=`+strconv.Quote(f.Tenant))
	}
	if f.Status != "" {
		sel = append(sel, `status=`+strconv.Quote(f.Status))
	}
	q := "{" + strings.Join(sel, ",") + "}"
	if f.Model == "" && f.EndUser == "" {
		return q, nil
	}
	q += " | json"
	if f.Model != "" {
		q += ` | model=` + strconv.Quote(f.Model)
	}
	if f.EndUser != "" {
		q += ` | end_user=` + strconv.Quote(f.EndUser)
	}
	return q, nil
}

func (f Filter) validate() error {
	if f.Tenant != "" {
		if err := checkTenant(f.Tenant); err != nil {
			return err
		}
	}
	if f.Status != "" && f.Status != StatusSuccess && f.Status != StatusFailure {
		return fmt.Errorf("valeur de --status invalide « %s » : %s ou %s attendu", f.Status, StatusSuccess, StatusFailure)
	}
	if f.Model != "" && !modelRE.MatchString(f.Model) {
		return fmt.Errorf("valeur de --model invalide « %s » : 1 à 128 caractères parmi lettres, chiffres et . _ : / -", f.Model)
	}
	if f.EndUser != "" && !endUserRE.MatchString(f.EndUser) {
		return fmt.Errorf("valeur de --end-user invalide « %s » : 1 à 254 caractères, sans espace, guillemet, barre oblique inverse, accolade ni barre verticale", f.EndUser)
	}
	if f.Limit < 0 || f.Limit > MaxLimit {
		return fmt.Errorf("valeur de --limit invalide « %d » : de 1 à %d", f.Limit, MaxLimit)
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return fmt.Errorf("période invalide : la fin (%s) ne suit pas le début (%s)", f.Until.Format(time.RFC3339), f.Since.Format(time.RFC3339))
	}
	if !f.Since.IsZero() && f.Until.IsZero() && !time.Now().After(f.Since) {
		return fmt.Errorf("période invalide : le début (%s) est dans le futur, et la fin est maintenant", f.Since.Format(time.RFC3339))
	}
	return nil
}

// checkTenant accepts a tenant name (a DNS label) or PlatformTenant.
func checkTenant(t string) error {
	if t == PlatformTenant || (len(t) <= 63 && tenantRE.MatchString(t)) {
		return nil
	}
	return fmt.Errorf("valeur de --tenant invalide « %s » : nom de locataire (minuscules, chiffres et tirets) ou %s attendu", t, PlatformTenant)
}

// limit returns the number of entries the filter asks for.
func (f Filter) limit() int {
	if f.Limit == 0 {
		return DefaultLimit
	}
	return f.Limit
}
