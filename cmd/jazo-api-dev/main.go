// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

// Command jazo-api-dev is the development server of the console (removable API/console part,
// D42): the handler of jazo-api (api.NewHandler, the embedded console, the real
// token verifier) over the fakes of internal/api/apitest and a fake OIDC
// issuer (internal/api/auth/fakeissuer) with four personas. It needs no
// cluster. It listens on loopback addresses only and is never shipped: not in
// the CLI, not in internal/apiimage, not in the image (test/policy checks it).
//
//	jazo-api-dev --bind-address=127.0.0.1:8787 --issuer-address=127.0.0.1:8788 --token-lifetime=5m --fail=loki
//
// The console is served on http://<bind-address>/. The issuer is served over
// HTTPS with a certificate made at start (jazo-api only accepts an https
// issuer in its Content-Security-Policy); a browser asks once to accept it.
// For the browser tests, the issuer address also answers POST /__dev/reset
// (seed data, personas, token lifetime — ?tokenLifetime=20s for one test —,
// no revocation and no failure, as at start) and POST /__dev/fail?backend=loki
// or prometheus (503 backend_unavailable from then on).
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	stdlog "log"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	platform "jazo.ai/platform"
	"jazo.ai/platform/internal/api"
	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/auth/fakeissuer"
	"jazo.ai/platform/internal/api/ui"
	"jazo.ai/platform/internal/catalog"
)

const (
	audience = "jazo-api"
	// maxTokenLifetime bounds --token-lifetime and ?tokenLifetime=.
	maxTokenLifetime = 24 * time.Hour
)

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

// config is what the options give.
type config struct {
	bind, issuer string
	lifetime     time.Duration
	fail         []string
}

func parseArgs(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("jazo-api-dev", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c config
	fs.StringVar(&c.bind, "bind-address", "127.0.0.1:8787", "loopback address of the console and of the API (http)")
	fs.StringVar(&c.issuer, "issuer-address", "127.0.0.1:8788", "loopback address of the fake OIDC issuer (https)")
	fs.DurationVar(&c.lifetime, "token-lifetime", fakeissuer.DefaultTokenLifetime, "lifetime of the access tokens")
	failF := fs.String("fail", "", "backends that answer 503 from the start: loki, prometheus (comma-separated)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("argument inattendu : %q", fs.Arg(0))
	}
	for _, a := range []struct{ name, v string }{{"--bind-address", c.bind}, {"--issuer-address", c.issuer}} {
		if err := loopback(a.v); err != nil {
			return c, fmt.Errorf("option %s : %w", a.name, err)
		}
	}
	if c.bind == c.issuer {
		return c, errors.New("--bind-address et --issuer-address doivent différer")
	}
	if err := validLifetime(c.lifetime); err != nil {
		return c, fmt.Errorf("option --token-lifetime : %w", err)
	}
	if *failF != "" {
		for _, b := range strings.Split(*failF, ",") {
			if b != "loki" && b != "prometheus" {
				return c, fmt.Errorf("option --fail : %q inconnu, loki ou prometheus attendu", b)
			}
			c.fail = append(c.fail, b)
		}
	}
	return c, nil
}

// loopback accepts only an IPv4 loopback literal with a port: neither an empty
// host, 0.0.0.0, a host name (localhost included: it could resolve elsewhere)
// nor IPv6 (jazo-api writes the issuer origin into its CSP, which takes a
// host name or an IPv4 address).
func loopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q : hôte:port attendu", addr)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsLoopback() {
		return fmt.Errorf("%q : seule une adresse de bouclage IPv4 (127.0.0.0/8) est acceptée", addr)
	}
	if p, err := netip.ParseAddrPort(addr); err != nil || p.Port() == 0 || port == "" {
		return fmt.Errorf("%q : port invalide", addr)
	}
	return nil
}

func validLifetime(d time.Duration) error {
	if d < time.Second || d > maxTokenLifetime {
		return fmt.Errorf("%s : de 1 s à 24 h", d)
	}
	return nil
}

func run(args []string, stderr io.Writer) int {
	c, err := parseArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "jazo-api-dev : %v\n", err)
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := serve(ctx, c, log, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "jazo-api-dev : %v\n", err)
		return 1
	}
	return 0
}

// devServer holds the state reset by POST /__dev/reset.
type devServer struct {
	cfg     config
	issuer  *fakeissuer.Issuer
	console string      // origin of the console
	options api.Options // Verifier, Catalog, UI, Log, Version; the backends are set by reset

	mu      sync.Mutex
	current *backends
	handler atomic.Pointer[http.Handler]
}

// newDevServer registers the console client on iss and seeds everything.
func newDevServer(c config, iss *fakeissuer.Issuer, consoleOrigin string, o api.Options) *devServer {
	// D36: the console signs in back to /auth/callback/ and logs out back to /.
	iss.RegisterClient([]string{consoleOrigin + "/auth/callback/"}, []string{consoleOrigin + "/"})
	d := &devServer{cfg: c, issuer: iss, console: consoleOrigin, options: o}
	d.reset(c.lifetime)
	return d
}

// issuerMux serves the issuer address: the realm, the home page, the fake
// Grafana (grafanaUrl of the console) and the test routes.
func (d *devServer) issuerMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/realms/", d.issuer.Handler())
	mux.HandleFunc("GET /{$}", d.serveHome)
	// The views of platform-core are embedded: a failure is a broken build.
	views, err := grafanaViews()
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /grafana/d/{uid}", d.serveGrafana(views))
	d.devRoutes(mux)
	return mux
}

var homeTmpl = template.Must(template.New("home").Parse(`<!DOCTYPE html>
<html lang="fr">
<head><meta charset="utf-8"><title>jazo-api-dev — émetteur factice</title></head>
<body>
<main>
<h1>Émetteur OIDC factice de jazo-api-dev</h1>
<p>Cette adresse imite le realm Keycloak <code>jazo</code> pour le serveur de développement de la console : aucun cluster, aucune donnée réelle, jamais livré.
Si votre navigateur vous a demandé d'accepter son certificat autosigné, c'est fait : la connexion à la console fonctionnera désormais.</p>
<h2>Personnes proposées à la connexion (sans mot de passe)</h2>
<ul>
{{range .Personas}}<li><code>{{.ID}}</code>{{if .Groups}} — groupes : {{range $n, $g := .Groups}}{{if $n}}, {{end}}<code>{{$g}}</code>{{end}}{{else}} — aucun groupe, aucun rôle{{end}}</li>
{{end}}</ul>
<p><a href="{{.Console}}">Retour à la console</a></p>
</main>
</body>
</html>
`))

// serveHome is the page a person opens once to accept the certificate: what
// this is, the personas, a link to the console; no token, no secret.
func (d *devServer) serveHome(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	_ = homeTmpl.Execute(w, struct {
		Personas []fakeissuer.Persona
		Console  string
	}{d.issuer.Personas(), d.console + "/"})
}

// reset gives the API fresh seeded fakes and the issuer its personas back,
// with the given token lifetime and the failures of --fail.
func (d *devServer) reset(lifetime time.Duration) {
	b := newBackends(time.Now())
	for _, f := range d.cfg.fail {
		_ = b.fail(f) // validated by parseArgs
	}
	o := d.options
	o.Product, o.Audit, o.Metrics = b.product, b.audit, b.metrics
	h := api.NewHandler(o)
	d.mu.Lock()
	d.current = b
	d.handler.Store(&h)
	d.issuer.Reset()
	for _, p := range personas {
		d.issuer.AddPersona(p.id, p.id, p.groups)
	}
	d.issuer.SetTokenLifetime(lifetime)
	d.mu.Unlock()
}

func (d *devServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	(*d.handler.Load()).ServeHTTP(w, r)
}

// devRoutes are the test endpoints, on the issuer address: reset, revoke
// (the sessions of a persona end: its next renewal fails) and fail (loki and
// prometheus answer 503 backend_unavailable through the API, token makes the
// token endpoint answer 503), all undone by reset. A request from a page (it
// carries Origin) is refused: only the test runner calls them.
func (d *devServer) devRoutes(mux *http.ServeMux) {
	guard := func(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Origin") != "" {
				http.Error(w, "réservé au banc de test", http.StatusForbidden)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("POST /__dev/reset", guard(func(w http.ResponseWriter, r *http.Request) {
		lifetime := d.cfg.lifetime
		if s := r.URL.Query().Get("tokenLifetime"); s != "" {
			v, err := time.ParseDuration(s)
			if err == nil {
				err = validLifetime(v)
			}
			if err != nil {
				http.Error(w, "tokenLifetime invalide : durée Go de 1 s à 24 h", http.StatusBadRequest)
				return
			}
			lifetime = v
		}
		d.reset(lifetime)
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /__dev/revoke", guard(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("persona")
		if !slices.ContainsFunc(d.issuer.Personas(), func(p fakeissuer.Persona) bool { return p.ID == id }) {
			http.Error(w, "personne inconnue", http.StatusNotFound)
			return
		}
		d.issuer.Revoke(id)
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /__dev/fail", guard(func(w http.ResponseWriter, r *http.Request) {
		backend := r.URL.Query().Get("backend")
		var err error
		d.mu.Lock()
		if backend == "token" {
			d.issuer.SetTokenUnavailable(true)
		} else {
			err = d.current.fail(backend)
		}
		d.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

func serve(ctx context.Context, c config, log *slog.Logger, stderr io.Writer) error {
	fsys, embedded := ui.Embedded()
	if !embedded {
		return errors.New("console non embarquée : lancez make console-dev (ou make console-build puis go build ./cmd/jazo-api-dev)")
	}
	cat, err := embeddedCatalog()
	if err != nil {
		return err
	}
	cert, pool, err := loadOrCreateCert(certDir, c.issuer)
	if err != nil {
		return fmt.Errorf("certificat de l'émetteur : %w", err)
	}
	// The verifier reads the keys over HTTPS: the process trusts the
	// certificate of its issuer, and nothing else is changed.
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	consoleOrigin, issuerOrigin := "http://"+c.bind, "https://"+c.issuer
	iss := fakeissuer.New(key)
	iss.SetBaseURL(issuerOrigin)
	verifier, err := auth.NewOIDCVerifier(ctx, iss.URL(), iss.JWKSURL(), audience, fakeissuer.ClientID)
	if err != nil {
		return err
	}
	console, err := ui.Handler(fsys, ui.Config{Issuer: iss.URL(), ClientID: fakeissuer.ClientID,
		GrafanaURL: issuerOrigin + "/grafana/", Version: "dev"})
	if err != nil {
		return fmt.Errorf("console : %w", err)
	}
	d := newDevServer(c, iss, consoleOrigin, api.Options{Verifier: verifier, Catalog: cat, Version: "dev", Log: log, UI: console})
	issuerMux := d.issuerMux()

	// Both addresses are taken before anything is served: a busy port stops
	// the start instead of leaving half a server.
	apiLn, err := net.Listen("tcp", c.bind)
	if err != nil {
		return err
	}
	issLn, err := net.Listen("tcp", c.issuer)
	if err != nil {
		_ = apiLn.Close()
		return err
	}
	apiSrv := &http.Server{Handler: d, ReadHeaderTimeout: 10 * time.Second}
	issSrv := &http.Server{Handler: issuerMux, ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		// A browser that has not accepted the certificate yet aborts the
		// handshake: expected here, not worth a line.
		ErrorLog: stdlog.New(dropTLSHandshake{stderr}, "", stdlog.LstdFlags)}
	errc := make(chan error, 2)
	go func() { errc <- issSrv.ServeTLS(issLn, "", "") }()
	go func() { errc <- apiSrv.Serve(apiLn) }()
	log.Info("jazo-api-dev démarré (serveur de développement, faux backends ; jamais livré)",
		"console", consoleOrigin+"/", "issuer", iss.URL(), "tokenLifetime", c.lifetime, "fail", strings.Join(c.fail, ","))
	_, _ = fmt.Fprintf(stderr, "\nConsole : %s/\nÉmetteur factice, à ouvrir une fois pour accepter son certificat autosigné (gardé dans %s) : %s/\nPersonnes (sans mot de passe) :\n",
		consoleOrigin, certDir, issuerOrigin)
	for _, p := range iss.Personas() {
		groups := strings.Join(p.Groups, ", ")
		if groups == "" {
			groups = "aucun groupe"
		}
		_, _ = fmt.Fprintf(stderr, "  %-10s %s\n", p.ID, groups)
	}
	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = apiSrv.Shutdown(shutdown)
	_ = issSrv.Shutdown(shutdown)
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

// dropTLSHandshake drops the "TLS handshake error" lines of net/http.
type dropTLSHandshake struct{ w io.Writer }

func (d dropTLSHandshake) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "TLS handshake error") {
		return len(p), nil
	}
	return d.w.Write(p)
}

// embeddedCatalog is the model catalogue of the embedded platform-core, the
// one jazo-api reads from its ConfigMap.
func embeddedCatalog() (catalog.Catalog, error) {
	f, err := platform.PlatformCore.Open("platform-core/models/catalog.yaml")
	if err != nil {
		return catalog.Catalog{}, fmt.Errorf("catalogue de modèles : %w", err)
	}
	defer func() { _ = f.Close() }()
	return catalog.Load(f)
}

// certDir keeps the certificate of the issuer between starts, so that a
// browser accepts it once (relative to the working directory: the root of the
// repository for make console-dev and make test-console; .tools/ is ignored
// by Git).
const certDir = ".tools/jazo-api-dev"

const (
	certFile = "issuer-cert.pem"
	keyFile  = "issuer-key.pem"
	// certLifetime and certMargin: a certificate is replaced when less than
	// a day of it remains.
	certLifetime = 90 * 24 * time.Hour
	certMargin   = 24 * time.Hour
)

// loadOrCreateCert returns the certificate kept in dir when it is for the IP
// of addr and valid for more than a day, or makes and keeps (0600) a new one;
// the pool trusts it. A kept one gets its modes tightened (files 0600,
// directory 0700) rather than trusted as found.
func loadOrCreateCert(dir, addr string) (tls.Certificate, *x509.CertPool, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	if c, err := tls.LoadX509KeyPair(filepath.Join(dir, certFile), filepath.Join(dir, keyFile)); err == nil && c.Leaf != nil &&
		time.Until(c.Leaf.NotAfter) > certMargin && len(c.Leaf.IPAddresses) == 1 && c.Leaf.IPAddresses[0].Equal(net.ParseIP(host)) {
		if err := tightenModes(dir); err != nil {
			return tls.Certificate{}, nil, err
		}
		return c, poolOf(c.Leaf), nil
	}
	c, pool, err := selfSigned(addr, time.Now().Add(certLifetime))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	if err := writeCert(dir, c); err != nil {
		return tls.Certificate{}, nil, err
	}
	return c, pool, nil
}

// tightenModes makes dir 0700 and the certificate and key in it 0600.
func tightenModes(dir string) error {
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	for _, name := range []string{certFile, keyFile} {
		if err := os.Chmod(filepath.Join(dir, name), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// writeCert keeps c in dir, readable by its owner only.
func writeCert(dir string, c tls.Certificate) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil { // an existing directory keeps its mode on MkdirAll
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
	if err != nil {
		return err
	}
	for name, block := range map[string]*pem.Block{
		certFile: {Type: "CERTIFICATE", Bytes: c.Certificate[0]},
		keyFile:  {Type: "PRIVATE KEY", Bytes: der},
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(block), 0o600); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o600); err != nil { // an existing file keeps its mode on WriteFile
			return err
		}
	}
	return nil
}

func poolOf(leaf *x509.Certificate) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return pool
}

// selfSigned makes a certificate for the IP of addr, valid until notAfter,
// and the pool that trusts it.
func selfSigned(addr string, notAfter time.Time) (tls.Certificate, *x509.CertPool, error) {
	host, _, _ := net.SplitHostPort(addr)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "jazo-api-dev (développement)"},
		NotBefore: notAfter.Add(-certLifetime - time.Hour), NotAfter: notAfter,
		IPAddresses: []net.IP{net.ParseIP(host)}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, poolOf(leaf), nil
}
