// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package verify

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"jazo.ai/platform/internal/audit"
)

const (
	// realmPath is the path of the realm jazo under the address of Keycloak.
	realmPath = "/realms/jazo"
	// stagingMarker is found in the issuer of every Let's Encrypt staging
	// certificate (« (STAGING) Let's Encrypt »).
	stagingMarker = "STAGING"
	// expiryWarning is the remaining validity under which the tls check warns.
	expiryWarning = 15 * 24 * time.Hour
	// chatPrompt and chatMaxTokens are the call of the api-chat check.
	chatPrompt    = "Dis bonjour en un mot."
	chatMaxTokens = 16
	// answerMax bounds the model answer a result repeats.
	answerMax = 60
	// messageMax bounds the error message of the API a result repeats.
	messageMax = 120
	// auditSkew is how far before the call the audit check reads the journal:
	// the clock of this machine and that of the cluster may differ.
	auditSkew = 5 * time.Minute
	// auditLimit is the number of entries the audit check reads at once.
	auditLimit = 1000
	// bodyMax bounds what a check reads of a response.
	bodyMax = 1 << 20
)

// auditPoll is the delay between two readings of the journal (a variable for
// the tests).
var auditPoll = 3 * time.Second

// response is what a check keeps of an HTTP answer.
type response struct {
	status int
	body   []byte
	// final is the address that answered, after the redirections.
	final *url.URL
	tls   *tls.ConnectionState
}

func send(hc *http.Client, req *http.Request) (*response, error) {
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyMax))
	if err != nil {
		return nil, err
	}
	return &response{status: resp.StatusCode, body: body, final: resp.Request.URL, tls: resp.TLS}, nil
}

func (r *run) get(ctx context.Context, rawURL string) (*response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return send(r.env.HTTP, req)
}

// endpoint is the address of the state under name, without a trailing slash;
// empty when the state does not hold it.
func (r *run) endpoint(name string) string {
	return strings.TrimRight(r.st().Endpoints[name], "/")
}

func missingEndpoint(name string) Result {
	return failed(fmt.Sprintf("l'état local ne donne pas l'adresse « %s »", name), "relancer « jazo upgrade », qui réécrit l'état local")
}

// hostOf is the host[:port] of rawURL, or rawURL itself when it has none.
func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

// unreachable is the failure of a request that got no HTTP answer. It names
// the host that did not answer (the one of the last redirection, if any) and
// tells a refused certificate from a host out of reach.
func unreachable(rawURL string, err error) Result {
	host := hostOf(rawURL)
	cause := short(err)
	var ue *url.Error
	if errors.As(err, &ue) {
		host = hostOf(ue.URL)
		cause = short(ue.Err)
		if ue.Timeout() {
			cause = "aucune réponse dans le délai imparti"
		}
	}
	switch {
	case errors.Is(err, errTooManyRedirects):
		return failed(host+" : "+errTooManyRedirects.Error(), "vérifier l'adresse publique de "+host+" et la configuration du SSO")
	case certError(err):
		return failed(fmt.Sprintf("certificat de %s refusé : %s", host, cause),
			"vérifier les certificats (kubectl get certificate -A) et l'autorité de certification de l'état local ; en profil cloud, l'émetteur tls.issuer")
	}
	return failed(fmt.Sprintf("%s injoignable : %s", host, cause),
		fmt.Sprintf("vérifier que %s résout vers la plateforme et que le service répond (jazo status)", host))
}

func certError(err error) bool {
	var (
		verification *tls.CertificateVerificationError
		authority    x509.UnknownAuthorityError
		hostname     x509.HostnameError
		invalid      x509.CertificateInvalidError
	)
	return errors.As(err, &verification) || errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid)
}

// healthy is the check « GET address → 200 ».
func (r *run) healthy(ctx context.Context, base, path, fix string) Result {
	resp, err := r.get(ctx, base+path)
	if err != nil {
		return unreachable(base, err)
	}
	if resp.status != http.StatusOK {
		return failed(fmt.Sprintf("GET %s%s → HTTP %d", base, path, resp.status), fix)
	}
	return passed("%s%s → 200", base, path)
}

// tls checks the certificate of the API host: verified by the retained
// roots, not a staging one, not about to expire.
func (r *run) tls(ctx context.Context) Result {
	api := r.endpoint("api")
	if api == "" {
		return missingEndpoint("api")
	}
	resp, err := r.get(ctx, api+"/health/liveliness")
	if err != nil {
		return unreachable(api, err)
	}
	host := hostOf(api)
	if resp.tls == nil || len(resp.tls.PeerCertificates) == 0 {
		return failed(host+" ne répond pas en HTTPS", "vérifier l'adresse « api » de l'état local")
	}
	cert := resp.tls.PeerCertificates[0]
	issuer := cert.Issuer.CommonName
	if issuer == "" {
		issuer = cert.Issuer.String()
	}
	until := cert.NotAfter.Format("2006-01-02")
	var findings, fixes []string
	if strings.Contains(strings.ToUpper(cert.Issuer.String()), stagingMarker) {
		findings = append(findings, "émis par Let's Encrypt staging ("+issuer+"), que les navigateurs refusent")
		fixes = append(fixes, "passer tls.issuer à prod dans jazo.yaml puis relancer « jazo install --config jazo.yaml »")
	}
	if left := time.Until(cert.NotAfter); left < expiryWarning {
		findings = append(findings, fmt.Sprintf("expire dans %d jour(s) (%s)", int(left.Hours()/24), until))
		fixes = append(fixes, "vérifier le renouvellement par cert-manager (kubectl get certificate -A)")
	}
	if len(findings) > 0 {
		return warned("certificat de "+host+" "+strings.Join(findings, " ; "), strings.Join(fixes, " ; "))
	}
	return passed("certificat de %s vérifié, émis par %s, valide jusqu'au %s", host, issuer, until)
}

// apiChat sends one short chat completion with the admin key and keeps its
// id for the audit check.
func (r *run) apiChat(ctx context.Context) Result {
	api := r.endpoint("api")
	if api == "" {
		return missingEndpoint("api")
	}
	if r.env.AdminKey == "" {
		return skipped("clé administrateur absente (voir le contrôle state)")
	}
	model := r.env.Model
	reply, refusal := chatOnce(ctx, r.env.HTTP, api, model, r.env.AdminKey, adminKeyFix)
	if refusal != nil {
		return *refusal
	}
	r.setChat(chatCall{ok: true, id: reply.id, at: reply.at})
	if reply.answer == "" {
		// A reasoning model may spend the few tokens asked before it answers.
		return passed("%s a répondu (raisonnement seul en %d jetons)", model, chatMaxTokens)
	}
	return passed("%s a répondu : « %s »", model, reply.answer)
}

// adminKeyFix is the correction of a chat call the API refuses for its key,
// when that key is the admin key of the local state.
const adminKeyFix = "vérifier la clé administrateur de l'état local (admin.key) et les clés du locataire (jazo key list)"

// chatReply is what a check keeps of a chat completion.
type chatReply struct {
	// id is the id of the completion, the one of its audit entry.
	id string
	// answer is the content of the answer, bounded to answerMax; empty when
	// the model spent its tokens reasoning.
	answer string
	// at is when the call started.
	at time.Time
}

// chatOnce asks model one short question at the API with key, within
// chatTimeout. It returns the reply, or the result of the check that called
// it when the API or the model did not answer as expected; keyFix is then
// the correction given when the API refuses the key.
func chatOnce(ctx context.Context, hc *http.Client, api, model, key, keyFix string) (chatReply, *Result) {
	fail := func(res Result) (chatReply, *Result) { return chatReply{}, &res }
	payload, err := json.Marshal(map[string]any{
		"model": model, "max_tokens": chatMaxTokens,
		"messages": []map[string]string{{"role": "user", "content": chatPrompt}},
	})
	if err != nil {
		return fail(failed("requête impossible à construire : "+short(err), "signaler cette erreur avec le rapport de jazo verify"))
	}
	target := api + "/v1/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return fail(failed("adresse « api » invalide dans l'état local : "+short(err), "relancer « jazo upgrade », qui réécrit l'état local"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := *hc
	client.Timeout = chatTimeout
	start := time.Now()
	resp, err := send(&client, req)
	if err != nil {
		return fail(unreachable(api, err))
	}
	if resp.status != http.StatusOK {
		return fail(chatRefused(target, model, key, keyFix, resp))
	}
	var out struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil || len(out.Choices) == 0 {
		return fail(failed(fmt.Sprintf("réponse illisible du modèle %s (HTTP 200)", model), "lire « jazo status » ; essayer un autre modèle avec --model"))
	}
	answer := clip(out.Choices[0].Message.Content, answerMax)
	if answer == "" && strings.TrimSpace(out.Choices[0].Message.Reasoning) == "" {
		return fail(failed(fmt.Sprintf("le modèle %s a répondu sans contenu", model), "lire « jazo model list » ; essayer un autre modèle avec --model"))
	}
	return chatReply{id: out.ID, answer: answer, at: start}, nil
}

// chatRefused is the failure of a chat completion the API answered with an
// error. It repeats the error message of the API, bounded and without key.
func chatRefused(target, model, key, keyFix string, resp *response) Result {
	detail := fmt.Sprintf("POST %s (modèle %s) → HTTP %d", target, model, resp.status)
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(resp.body, &body) == nil {
		// Redacted before it is bounded: a key cut in two would go unnoticed.
		if msg := clip(Redact(body.Error.Message, key), messageMax); msg != "" {
			detail += " : " + msg
		}
	}
	fix := "lire « jazo status »"
	switch resp.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		fix = keyFix
	case http.StatusBadRequest, http.StatusNotFound:
		fix = fmt.Sprintf("vérifier que le modèle « %s » est déployé (jazo model list) ou en choisir un autre avec --model", model)
	case http.StatusTooManyRequests:
		fix = "le quota ou le débit du locataire est atteint : jazo tenant list"
	}
	return failed(detail, fix)
}

func (r *run) setChat(c chatCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chat = c
}

// issuer is the OIDC issuer the platform must announce: the realm jazo at
// the address of Keycloak in the state. Empty when the state has no address.
func (r *run) issuer() string {
	auth := r.endpoint("auth")
	if auth == "" {
		return ""
	}
	return auth + realmPath
}

// auth checks that Keycloak announces the realm jazo under its public address.
func (r *run) auth(ctx context.Context) Result {
	want := r.issuer()
	if want == "" {
		return missingEndpoint("auth")
	}
	doc := want + "/.well-known/openid-configuration"
	resp, err := r.get(ctx, doc)
	if err != nil {
		return unreachable(want, err)
	}
	if resp.status != http.StatusOK {
		return failed(fmt.Sprintf("GET %s → HTTP %d", doc, resp.status), "vérifier Keycloak et le realm jazo (jazo status)")
	}
	got, ok := jsonString(resp.body, "issuer")
	switch {
	case !ok:
		return failed("document OIDC illisible à "+doc, "vérifier Keycloak et le realm jazo (jazo status)")
	case !sameAddress(got, want):
		return failed(fmt.Sprintf("l'émetteur annoncé (%s) n'est pas %s", clip(got, messageMax), want),
			"vérifier le nom d'hôte public de Keycloak ; relancer « jazo upgrade »")
	}
	return passed("émetteur OIDC %s", want)
}

// grafana checks that Grafana answers.
func (r *run) grafana(ctx context.Context) Result {
	base := r.endpoint("grafana")
	if base == "" {
		return missingEndpoint("grafana")
	}
	return r.healthy(ctx, base, "/api/health", "lire « jazo status »")
}

// sso checks that the login of Grafana lands on the login page of Keycloak.
func (r *run) sso(ctx context.Context) Result {
	grafana, auth := r.endpoint("grafana"), r.endpoint("auth")
	switch {
	case grafana == "":
		return missingEndpoint("grafana")
	case auth == "":
		return missingEndpoint("auth")
	}
	resp, err := r.get(ctx, grafana+"/login/generic_oauth")
	if err != nil {
		return unreachable(grafana, err)
	}
	want := hostOf(auth)
	fix := "vérifier la connexion OIDC de Grafana (auth.generic_oauth) et son client dans le realm jazo ; relancer « jazo upgrade »"
	switch {
	case !sameHost(resp.final, auth):
		return failed(fmt.Sprintf("la connexion de Grafana aboutit sur %s (HTTP %d), attendu : %s", resp.final.Host, resp.status, want), fix)
	case resp.status != http.StatusOK:
		return failed(fmt.Sprintf("la page de connexion de %s répond HTTP %d", want, resp.status), fix)
	}
	return passed("la connexion de Grafana aboutit sur la page de connexion de %s", want)
}

// chatUI checks that the chat interface answers.
func (r *run) chatUI(ctx context.Context) Result {
	base := r.endpoint("chat")
	if base == "" {
		return skipped("l'état local ne donne pas l'adresse « chat » (installation antérieure à l'interface de chat)")
	}
	return r.healthy(ctx, base, "/health", "lire « jazo status »")
}

// console checks that the console is served with the expected issuer and
// that jazo-api answers behind it.
func (r *run) console(ctx context.Context) Result {
	cfg := r.st().Config
	if cfg == nil || cfg.Domain == "" {
		return skipped("l'état local ne décrit pas la configuration de la plateforme : adresse de la console inconnue")
	}
	base := cfg.BaseURL("console")
	fix := "lire « jazo status » ; relancer « jazo upgrade »"
	conf := base + "/console-config.json"
	resp, err := r.get(ctx, conf)
	if err != nil {
		return unreachable(base, err)
	}
	if resp.status != http.StatusOK {
		return failed(fmt.Sprintf("GET %s → HTTP %d", conf, resp.status), fix)
	}
	got, ok := jsonString(resp.body, "issuer")
	switch want := r.issuer(); {
	case !ok:
		return failed("configuration de la console illisible à "+conf, fix)
	case want != "" && !sameAddress(got, want):
		return failed(fmt.Sprintf("la console annonce l'émetteur %s, attendu : %s", clip(got, messageMax), want), fix)
	}
	if res := r.healthy(ctx, base, "/healthz", fix); res.Level != LevelOK {
		return res
	}
	return passed("%s servie (émetteur %s), jazo-api répond", base, got)
}

// audit checks that the call of api-chat reaches the audit journal.
func (r *run) audit(ctx context.Context) Result {
	r.mu.Lock()
	call := r.chat
	r.mu.Unlock()
	if !call.ok {
		return skipped("l'appel du contrôle api-chat n'a pas abouti")
	}
	fix := "vérifier le collecteur d'audit et Loki (kubectl -n " + audit.LokiNamespace + " get pods) ; lire « jazo audit --since 10m »"
	switch {
	case call.id == "":
		return failed("la réponse du contrôle api-chat ne porte pas d'identifiant : appel introuvable dans le journal", "signaler cette erreur avec le rapport de jazo verify")
	case r.env.Audit == nil:
		return failed("journal d'audit inaccessible", fix)
	}
	tenant := r.st().Tenant
	if tenant == "" {
		tenant = DefaultTenant
	}
	filter := audit.Filter{Tenant: tenant, Since: call.at.Add(-auditSkew), Limit: auditLimit}
	deadline := time.Now().Add(r.env.AuditWait)
	var lastErr error
	for {
		qctx, cancel := context.WithTimeout(ctx, requestTimeout)
		entries, err := r.env.Audit.Query(qctx, filter)
		cancel()
		lastErr = err
		for _, e := range entries {
			if err == nil && e.ID == call.id {
				return passed("appel journalisé pour le locataire %s, %s après l'appel", tenant, seconds(time.Since(call.at)))
			}
		}
		wait := min(auditPoll, time.Until(deadline))
		if wait <= 0 || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	detail := fmt.Sprintf("l'appel du contrôle api-chat n'apparaît pas dans le journal d'audit du locataire %s après %s", tenant, seconds(r.env.AuditWait))
	if lastErr != nil {
		detail += " ; dernière erreur : " + short(lastErr)
	}
	return failed(detail, fix)
}

// seconds renders d as whole seconds: « 12 s ».
func seconds(d time.Duration) string {
	return fmt.Sprintf("%d s", int(d.Round(time.Second).Seconds()))
}

// jsonString reads the string under key of the JSON object raw.
func jsonString(raw []byte, key string) (string, bool) {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return "", false
	}
	s, ok := doc[key].(string)
	return s, ok
}

// clip puts s on one line and bounds it to limit characters.
func clip(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit]) + "…"
	}
	return s
}

// sameAddress tells whether a and b name the same http(s) address: the scheme
// and the host are compared in lower case, and the port may be written or
// omitted when it is the default one (443 for https, 80 for http). The cloud
// profile hands https://auth.<domain>:443 to Grafana and to the console while
// Keycloak announces https://auth.<domain>; jazo-api holds both for the same
// issuer (auth.canonicalIssuer). The path is compared as is.
func sameAddress(a, b string) bool {
	return canonicalAddress(a) == canonicalAddress(b)
}

// sameHost tells whether u is served under the scheme and the host of rawURL,
// the default port written or omitted.
func sameHost(u *url.URL, rawURL string) bool {
	other, err := url.Parse(rawURL)
	return err == nil && u.Scheme == other.Scheme && canonicalHost(u) == canonicalHost(other)
}

// canonicalAddress is the comparison form of rawURL, or rawURL itself when it
// is not an http(s) URL.
func canonicalAddress(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return rawURL
	}
	c := *u
	c.Host = canonicalHost(u)
	return c.String()
}

// canonicalHost is the host of u in lower case, without its port when it is
// the default one of the scheme.
func canonicalHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port == "" || (port == "443" && u.Scheme == "https") || (port == "80" && u.Scheme == "http") {
		return host
	}
	return host + ":" + port
}
