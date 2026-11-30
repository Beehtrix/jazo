// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Package config loads and validates the jazo.yaml platform configuration.
package config

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"jazo.ai/platform/internal/artifact"
)

// Profile identifies the deployment target.
type Profile string

// Supported deployment profiles.
const (
	ProfileLocal  Profile = "local"
	ProfileCloud  Profile = "cloud"
	ProfileOnprem Profile = "onprem"
)

// Ports are the host ports exposed by the local cluster; 80/443 (those of
// the load balancer) in cloud.
type Ports struct {
	HTTP  int `yaml:"http"`
	HTTPS int `yaml:"https"`
}

// Registry describes the container registry: the k3d registry Name/Port
// in local, an existing registry Host/Namespace with credentials in cloud.
type Registry struct {
	Name string `yaml:"name,omitempty"`
	Port int    `yaml:"port,omitempty"`
	// Host is the registry host in cloud (e.g. rg.fr-par.scw.cloud).
	Host string `yaml:"host,omitempty"`
	// Namespace is the path under Host holding the jazo/* repositories.
	Namespace string       `yaml:"namespace,omitempty"`
	Auth      RegistryAuth `yaml:"auth,omitempty"`
	// PullAuth, when its CredentialsFile is set, holds the read-only key
	// written to the in-cluster pull Secrets (cloud): Auth then only serves
	// the pushes from this machine and never enters the cluster.
	PullAuth RegistryPullAuth `yaml:"pullAuth,omitempty"`
}

// RegistryAuth names the registry credentials: the user, and the
// environment variable holding the password (never the password itself).
type RegistryAuth struct {
	User        string `yaml:"user,omitempty"`
	PasswordEnv string `yaml:"passwordEnv,omitempty"`
}

// RegistryPullAuth names the pull-only registry credentials: the user, and
// a file of SCW_ACCESS_KEY=... / SCW_SECRET_KEY=... lines whose secret key is
// the password (never the password itself).
type RegistryPullAuth struct {
	User            string `yaml:"user,omitempty"`
	CredentialsFile string `yaml:"credentialsFile,omitempty"`
}

// DefaultLoadBalancerZone is the zone of the reserved load balancer IP when
// loadBalancerZone is not set (that of the lab).
const DefaultLoadBalancerZone = "fr-par-2"

// DefaultLoadBalancerSourceRanges leaves the load balancer open to all
// sources when loadBalancerSourceRanges is not set.
var DefaultLoadBalancerSourceRanges = []string{"0.0.0.0/0"}

// TLS modes and issuers of the cloud profile.
const (
	TLSModeHTTP01    = "http01"
	TLSModeDNS01     = "dns01"
	TLSIssuerStaging = "staging"
	TLSIssuerProd    = "prod"
)

// TLS configures the Let's Encrypt certificates of the cloud profile.
type TLS struct {
	// Mode is the ACME challenge: http01 or dns01.
	Mode string `yaml:"mode,omitempty"`
	// Issuer is staging (default) or prod.
	Issuer    string `yaml:"issuer,omitempty"`
	ACMEEmail string `yaml:"acmeEmail,omitempty"`
}

// DNS configures the DNS-01 challenge (tls.mode dns01).
type DNS struct {
	// CredentialsFile holds SCW_ACCESS_KEY=... and SCW_SECRET_KEY=... lines.
	CredentialsFile string `yaml:"credentialsFile,omitempty"`
}

// Bounds and default of audit.retentionDays.
const (
	DefaultAuditRetentionDays = 365
	minAuditRetentionDays     = 1
	maxAuditRetentionDays     = 3650
)

// Bounds and default of audit.spendLogRetentionDays (D32).
const (
	DefaultSpendLogRetentionDays = 35
	minSpendLogRetentionDays     = 1
	maxSpendLogRetentionDays     = 3650
)

// Audit configures the audit journal (Loki, components/audit).
type Audit struct {
	// RetentionDays is how long the audit entries are kept (365 by default).
	RetentionDays int `yaml:"retentionDays,omitempty"`
	// SpendLogRetentionDays is how long LiteLLM's spend logs, which keep the
	// end-user identifier, are kept (35 by default, D32). They are purged by
	// the CronJob jazo-gateway/spend-log-purge.
	SpendLogRetentionDays int `yaml:"spendLogRetentionDays,omitempty"`
}

// DefaultCostCurrency is the currency of the cost model when cost.currency is not set.
const DefaultCostCurrency = "EUR"

// Cost holds the parameters of the cost model (ADR 0010): the hourly price
// of a reserved GPU, given (GPUHour) or derived from GPU, and the reference
// price of an external API the platform is compared with.
type Cost struct {
	// Currency is an ISO 4217 code, shown next to the amounts (EUR by default).
	Currency string `yaml:"currency,omitempty"`
	// GPUHour is the price of one GPU for one hour; when positive it wins
	// over the breakdown of GPU.
	GPUHour float64 `yaml:"gpuHour,omitempty"`
	GPU     GPUCost `yaml:"gpu,omitempty"`
	// APIReferencePerMillionTokens is the price of a million tokens of the
	// reference API (0: not set).
	APIReferencePerMillionTokens float64 `yaml:"apiReferencePerMillionTokens,omitempty"`
}

// GPUCost breaks the hourly price of a GPU down into its amortised purchase,
// its power draw and its licence.
type GPUCost struct {
	PurchasePrice     float64 `yaml:"purchasePrice,omitempty"`
	AmortizationYears float64 `yaml:"amortizationYears,omitempty"`
	PowerWatts        float64 `yaml:"powerWatts,omitempty"`
	KWhPrice          float64 `yaml:"kWhPrice,omitempty"`
	LicensePerYear    float64 `yaml:"licensePerYear,omitempty"`
}

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// ValidCurrency checks a cost currency: an ISO 4217 code in three capitals.
// The message is meant for the user.
func ValidCurrency(code string) error {
	if !currencyRe.MatchString(code) {
		return fmt.Errorf("cost.currency %q invalide : code ISO 4217 en trois majuscules attendu, par exemple EUR", code)
	}
	return nil
}

// validate checks that every amount is a finite number, zero or positive, and
// that a purchase price comes with its amortisation period.
func (c Cost) validate() error {
	if err := ValidCurrency(c.Currency); err != nil {
		return err
	}
	for _, f := range []struct {
		key   string
		value float64
	}{
		{"cost.gpuHour", c.GPUHour},
		{"cost.gpu.purchasePrice", c.GPU.PurchasePrice},
		{"cost.gpu.amortizationYears", c.GPU.AmortizationYears},
		{"cost.gpu.powerWatts", c.GPU.PowerWatts},
		{"cost.gpu.kWhPrice", c.GPU.KWhPrice},
		{"cost.gpu.licensePerYear", c.GPU.LicensePerYear},
		{"cost.apiReferencePerMillionTokens", c.APIReferencePerMillionTokens},
	} {
		if math.IsNaN(f.value) || math.IsInf(f.value, 0) || f.value < 0 {
			return fmt.Errorf("%s doit être un nombre positif ou nul (valeur : %v)", f.key, f.value)
		}
	}
	if c.GPU.PurchasePrice > 0 && c.GPU.AmortizationYears == 0 {
		return errors.New("cost.gpu.amortizationYears doit être positif quand cost.gpu.purchasePrice est renseigné")
	}
	return nil
}

// PlatformCore selects the platform-core manifests to install.
type PlatformCore struct {
	Version string `yaml:"version"` // empty = binary version
	Dir     string `yaml:"dir"`     // empty = embedded content
}

// Config is the jazo.yaml schema.
type Config struct {
	Name          string       `yaml:"name"`
	Profile       Profile      `yaml:"profile"`
	Domain        string       `yaml:"domain"`
	AllowInternet bool         `yaml:"allowInternet"`
	Ports         Ports        `yaml:"ports"`
	Registry      Registry     `yaml:"registry"`
	PlatformCore  PlatformCore `yaml:"platformCore"`
	// Cloud profile only.
	Kubeconfig     string `yaml:"kubeconfig,omitempty"`
	LoadBalancerIP string `yaml:"loadBalancerIP,omitempty"`
	// LoadBalancerZone is the zone of the load balancer, that of the
	// reserved IP (Scaleway: fr-par-2 in the lab).
	LoadBalancerZone string `yaml:"loadBalancerZone,omitempty"`
	// LoadBalancerSourceRanges are the CIDRs allowed to reach the load
	// balancer (0.0.0.0/0 by default).
	LoadBalancerSourceRanges []string `yaml:"loadBalancerSourceRanges,omitempty"`
	TLS                      TLS      `yaml:"tls,omitempty"`
	DNS                      DNS      `yaml:"dns,omitempty"`
	Audit                    Audit    `yaml:"audit,omitempty"`
	Cost                     Cost     `yaml:"cost,omitempty"`
}

var (
	domainRe = regexp.MustCompile(`^[a-z0-9.-]+$`)
	zoneRe   = regexp.MustCompile(`^[a-z]{2}-[a-z]{3}-[0-9]+$`)
)

// Default returns the default configuration for profile p. In cloud the
// kubeconfig, domain, registry, load balancer IP and ACME email have no
// default: Validate requires them.
func Default(p Profile) *Config {
	if p == ProfileCloud {
		return &Config{
			Name:          "jazo",
			Profile:       p,
			AllowInternet: true,
			Ports:         Ports{HTTP: 80, HTTPS: 443},
			Registry: Registry{
				Auth:     RegistryAuth{User: "nologin", PasswordEnv: "SCW_SECRET_KEY"},
				PullAuth: RegistryPullAuth{User: "nologin"},
			},
			LoadBalancerZone:         DefaultLoadBalancerZone,
			LoadBalancerSourceRanges: slices.Clone(DefaultLoadBalancerSourceRanges),
			TLS:                      TLS{Mode: TLSModeHTTP01, Issuer: TLSIssuerStaging},
			Audit:                    Audit{RetentionDays: DefaultAuditRetentionDays, SpendLogRetentionDays: DefaultSpendLogRetentionDays},
			Cost:                     Cost{Currency: DefaultCostCurrency},
		}
	}
	return &Config{
		Name:          "jazo",
		Profile:       p,
		Domain:        "127.0.0.1.sslip.io",
		AllowInternet: true,
		Ports:         Ports{HTTP: 8080, HTTPS: 8443},
		Registry:      Registry{Name: "jazo-registry", Port: 5111},
		Audit:         Audit{RetentionDays: DefaultAuditRetentionDays, SpendLogRetentionDays: DefaultSpendLogRetentionDays},
		Cost:          Cost{Currency: DefaultCostCurrency},
	}
}

// Load reads path, applies the defaults of the file's profile, overlays the
// file content, then the overrides (command-line flags), and validates the result.
func Load(path string, overrides ...func(*Config)) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // user-supplied config path
	if err != nil {
		return nil, fmt.Errorf("lecture de %s : %w", path, err)
	}

	var head struct {
		Profile Profile `yaml:"profile"`
	}
	if err := yaml.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("%s invalide : %w", path, err)
	}
	switch head.Profile {
	case "":
		return nil, fmt.Errorf("%s : la clé « profile » est obligatoire", path)
	case ProfileLocal, ProfileCloud, ProfileOnprem:
	default:
		return nil, fmt.Errorf("%s : profil inconnu %q", path, head.Profile)
	}

	cfg := Default(head.Profile)
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s invalide : %w", path, err)
	}
	for _, o := range overrides {
		o(cfg)
	}
	cfg.Kubeconfig = ExpandHome(cfg.Kubeconfig)
	cfg.DNS.CredentialsFile = ExpandHome(cfg.DNS.CredentialsFile)
	cfg.Registry.PullAuth.CredentialsFile = ExpandHome(cfg.Registry.PullAuth.CredentialsFile)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%s : %w", path, err)
	}
	return cfg, nil
}

// ExpandHome replaces a leading "~/" by the home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// Validate checks the configuration for consistency.
func (c *Config) Validate() error {
	if c.Profile != ProfileLocal && c.Profile != ProfileCloud {
		return fmt.Errorf("profil %q non pris en charge (seuls « local » et « cloud » le sont)", c.Profile)
	}
	if c.Name == "" {
		return errors.New("le nom ne peut pas être vide")
	}
	if c.Profile == ProfileCloud {
		if err := c.validateCloud(); err != nil {
			return err
		}
	}
	if !domainRe.MatchString(c.Domain) {
		return fmt.Errorf("domaine %q invalide : minuscules, chiffres, « . » et « - » uniquement", c.Domain)
	}
	if err := checkPort("ports.http", c.Ports.HTTP); err != nil {
		return err
	}
	if err := checkPort("ports.https", c.Ports.HTTPS); err != nil {
		return err
	}
	if r := c.Audit.RetentionDays; r < minAuditRetentionDays || r > maxAuditRetentionDays {
		return fmt.Errorf("audit.retentionDays doit être compris entre %d et %d (valeur : %d)", minAuditRetentionDays, maxAuditRetentionDays, r)
	}
	if r := c.Audit.SpendLogRetentionDays; r < minSpendLogRetentionDays || r > maxSpendLogRetentionDays {
		return fmt.Errorf("audit.spendLogRetentionDays doit être compris entre %d et %d (valeur : %d)", minSpendLogRetentionDays, maxSpendLogRetentionDays, r)
	}
	if err := c.Cost.validate(); err != nil {
		return err
	}
	if c.Profile == ProfileCloud {
		return nil
	}
	if c.Registry.PullAuth.CredentialsFile != "" {
		return errors.New("registry.pullAuth : profil cloud uniquement (le registre k3d local n'a pas d'identifiants)")
	}
	return checkPort("registry.port", c.Registry.Port)
}

// validateCloud checks the fields the cloud profile requires: it installs on
// a provided cluster (kubeconfig), behind a reserved load balancer IP that
// the domain resolves to, from an authenticated registry.
func (c *Config) validateCloud() error {
	required := []struct{ field, value string }{
		{"kubeconfig", c.Kubeconfig},
		{"domain", c.Domain},
		{"registry.host", c.Registry.Host},
		{"registry.namespace", c.Registry.Namespace},
		{"registry.auth.user", c.Registry.Auth.User},
		{"registry.auth.passwordEnv", c.Registry.Auth.PasswordEnv},
		{"loadBalancerIP", c.LoadBalancerIP},
		{"tls.acmeEmail", c.TLS.ACMEEmail},
	}
	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			return fmt.Errorf("profil cloud : « %s » est obligatoire", r.field)
		}
	}
	if net.ParseIP(c.LoadBalancerIP) == nil {
		return fmt.Errorf("loadBalancerIP %q : adresse IP invalide", c.LoadBalancerIP)
	}
	if c.Registry.PullAuth.CredentialsFile != "" && strings.TrimSpace(c.Registry.PullAuth.User) == "" {
		return errors.New("profil cloud : « registry.pullAuth.user » est obligatoire avec registry.pullAuth.credentialsFile")
	}
	if !zoneRe.MatchString(c.LoadBalancerZone) {
		return fmt.Errorf("loadBalancerZone %q invalide : zone attendue, par exemple fr-par-2", c.LoadBalancerZone)
	}
	for _, r := range c.LoadBalancerSourceRanges {
		if _, _, err := net.ParseCIDR(r); err != nil {
			return fmt.Errorf("loadBalancerSourceRanges : %q n'est pas un bloc CIDR (exemple : 203.0.113.0/24)", r)
		}
	}
	if strings.Contains(c.Registry.Host, "/") {
		return fmt.Errorf("registry.host %q : hôte seul attendu (le chemin va dans registry.namespace)", c.Registry.Host)
	}
	if err := artifact.RequireTLS(c.Registry.Host); err != nil {
		return fmt.Errorf("registry.host : %w", err)
	}
	switch c.TLS.Mode {
	case TLSModeHTTP01:
	case TLSModeDNS01:
		if c.DNS.CredentialsFile == "" {
			return errors.New("tls.mode dns01 : « dns.credentialsFile » est obligatoire")
		}
	default:
		return fmt.Errorf("tls.mode %q invalide : http01 ou dns01", c.TLS.Mode)
	}
	if c.TLS.Issuer != TLSIssuerStaging && c.TLS.Issuer != TLSIssuerProd {
		return fmt.Errorf("tls.issuer %q invalide : staging ou prod", c.TLS.Issuer)
	}
	if !strings.Contains(c.TLS.ACMEEmail, "@") {
		return fmt.Errorf("tls.acmeEmail %q : adresse e-mail invalide", c.TLS.ACMEEmail)
	}
	return nil
}

// AuditRetentionDays returns audit.retentionDays, or the default for a
// configuration recorded before the audit section existed (zero value).
func (c *Config) AuditRetentionDays() int {
	if c.Audit.RetentionDays == 0 {
		return DefaultAuditRetentionDays
	}
	return c.Audit.RetentionDays
}

// SpendLogRetentionDays returns audit.spendLogRetentionDays, or the default
// for a configuration recorded before the key existed (zero value).
func (c *Config) SpendLogRetentionDays() int {
	if c.Audit.SpendLogRetentionDays == 0 {
		return DefaultSpendLogRetentionDays
	}
	return c.Audit.SpendLogRetentionDays
}

// CostCurrency returns cost.currency, or EUR for a configuration recorded
// before the cost section existed (zero value).
func (c *Config) CostCurrency() string {
	if c.Cost.Currency == "" {
		return DefaultCostCurrency
	}
	return c.Cost.Currency
}

// ClusterIssuer returns the cert-manager ClusterIssuer of tls.issuer
// (letsencrypt-staging or letsencrypt-prod).
func (c *Config) ClusterIssuer() string {
	if c.TLS.Issuer == TLSIssuerProd {
		return "letsencrypt-prod"
	}
	return "letsencrypt-staging"
}

// RegistryPath returns <registry.host>/<registry.namespace>, the prefix of
// the jazo/* repositories in cloud.
func (c *Config) RegistryPath() string {
	return c.Registry.Host + "/" + strings.Trim(c.Registry.Namespace, "/")
}

// RegistryPassword reads the registry password from the environment
// variable named by registry.auth.passwordEnv.
func (c *Config) RegistryPassword() (string, error) {
	env := c.Registry.Auth.PasswordEnv
	v := os.Getenv(env)
	if v == "" {
		return "", fmt.Errorf("la variable d'environnement %s (registry.auth.passwordEnv) est vide : mot de passe du registre %s absent", env, c.Registry.Host)
	}
	return v, nil
}

// RegistryPullCredentials returns the user and password written to the
// in-cluster pull Secrets: those of registry.pullAuth (secret key of its
// file) when set, else the push credentials of registry.auth.
func (c *Config) RegistryPullCredentials() (user, password string, err error) {
	if c.Registry.PullAuth.CredentialsFile == "" {
		password, err = c.RegistryPassword()
		return c.Registry.Auth.User, password, err
	}
	key, err := readAPIKey(c.Registry.PullAuth.CredentialsFile, "de tirage du registre")
	if err != nil {
		return "", "", err
	}
	return c.Registry.PullAuth.User, key.SecretKey, nil
}

// APIKey is a Scaleway API key read from a credentials file.
type APIKey struct {
	AccessKey, SecretKey string
}

// DNSCredentials holds the Scaleway API key used by the DNS-01 webhook.
type DNSCredentials = APIKey

// ReadDNSCredentials reads SCW_ACCESS_KEY and SCW_SECRET_KEY from path, a
// shell-style file of KEY=VALUE lines (optional "export ", quotes and
// comments). Values never appear in errors.
func ReadDNSCredentials(path string) (*DNSCredentials, error) {
	return readAPIKey(path, "DNS")
}

// readAPIKey reads an API key file (see ReadDNSCredentials); what names the
// key in the errors.
func readAPIKey(path, what string) (*APIKey, error) {
	data, err := os.ReadFile(path) //nolint:gosec // user-supplied credentials path
	if err != nil {
		return nil, fmt.Errorf("lecture des identifiants %s %s : %w", what, path, err)
	}
	vals := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		vals[strings.TrimSpace(k)] = v
	}
	creds := &APIKey{AccessKey: vals["SCW_ACCESS_KEY"], SecretKey: vals["SCW_SECRET_KEY"]}
	var missing []string
	if creds.AccessKey == "" {
		missing = append(missing, "SCW_ACCESS_KEY")
	}
	if creds.SecretKey == "" {
		missing = append(missing, "SCW_SECRET_KEY")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("identifiants %s %s : %s absent(s)", what, path, strings.Join(missing, ", "))
	}
	return creds, nil
}

func checkPort(field string, p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%s : port %d hors de la plage 1-65535", field, p)
	}
	return nil
}

// BaseURL returns the HTTPS URL of host under the platform domain, without
// the port when it is 443.
func (c *Config) BaseURL(host string) string {
	u := "https://" + host + "." + c.Domain
	if c.Ports.HTTPS != 443 {
		u += ":" + strconv.Itoa(c.Ports.HTTPS)
	}
	return u
}
