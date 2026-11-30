// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package fakeissuer

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	endpoints = "/realms/" + Realm + "/protocol/openid-connect/"
	// sessionCookie keeps the single sign-on session of the browser, like
	// KEYCLOAK_SESSION: a new sign-in after a reload is then invisible.
	sessionCookie = "FAKE_KEYCLOAK_SESSION"
	maxFormBytes  = 64 << 10
)

// pkceRE is the form of a PKCE code verifier and of an S256 challenge
// (RFC 7636: 43 to 128 unreserved characters).
var pkceRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// Handler serves the realm: auth (sign-in page, then redirect with code and
// state), token (authorization_code with PKCE S256 and the exact
// redirect_uri; refresh_token), logout and certs.
func (i *Issuer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+endpoints+"auth", i.serveAuth)
	mux.HandleFunc("POST "+endpoints+"auth", i.serveAuth)
	mux.HandleFunc("POST "+endpoints+"token", i.serveToken)
	mux.HandleFunc("OPTIONS "+endpoints+"token", i.serveToken)
	mux.HandleFunc("GET "+endpoints+"logout", i.serveLogout)
	mux.HandleFunc("POST "+endpoints+"logout", i.serveLogout)
	mux.HandleFunc("GET "+endpoints+"certs", i.serveKeys)
	return mux
}

// authRequest holds the parameters of an authorization request.
type authRequest struct {
	ResponseType, ClientID, RedirectURI, Scope, State, Nonce string
	Challenge, ChallengeMethod, ResponseMode, Prompt         string
}

func authRequestOf(v url.Values) authRequest {
	return authRequest{
		ResponseType: v.Get("response_type"), ClientID: v.Get("client_id"), RedirectURI: v.Get("redirect_uri"),
		Scope: v.Get("scope"), State: v.Get("state"), Nonce: v.Get("nonce"),
		Challenge: v.Get("code_challenge"), ChallengeMethod: v.Get("code_challenge_method"),
		ResponseMode: v.Get("response_mode"), Prompt: v.Get("prompt"),
	}
}

func (i *Issuer) serveAuth(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		i.page(w, http.StatusBadRequest, "Requête de connexion illisible.", authRequest{}, nil)
		return
	}
	req := authRequestOf(r.Form)
	i.mu.Lock()
	registered := slices.Contains(i.redirects, req.RedirectURI)
	i.mu.Unlock()
	// Before anything else: an unknown client or redirect URI is never
	// redirected to.
	if req.ClientID != ClientID || !registered {
		i.page(w, http.StatusBadRequest, "Client ou URI de redirection inconnus.", authRequest{}, nil)
		return
	}
	switch {
	case req.ResponseType != "code":
		redirectError(w, r, req, "unsupported_response_type")
		return
	case req.ChallengeMethod != "S256" || !pkceRE.MatchString(req.Challenge),
		req.ResponseMode != "" && req.ResponseMode != "query":
		redirectError(w, r, req, "invalid_request")
		return
	}
	if r.Method == http.MethodPost {
		if r.PostForm.Get("action") == "deny" {
			redirectError(w, r, req, "access_denied")
			return
		}
		// The session and its code are made under one lock: a reset in
		// between cannot leave a code without its session.
		i.mu.Lock()
		now := i.clock()
		p, ok := i.persona(r.PostForm.Get("persona"))
		var sid, code string
		if ok {
			i.purge(now)
			sid = randomToken()
			i.sessions[sid] = &session{persona: p.ID, expires: now.Add(sessionLifetime)}
			code = i.grantCode(req, sid, now)
		}
		iss := i.realmURL()
		i.mu.Unlock()
		if !ok {
			i.page(w, http.StatusBadRequest, "Personne inconnue.", req, nil)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/realms/" + Realm + "/",
			HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
		redirectCode(w, r, req, code, sid, iss)
		return
	}
	prompts := strings.Fields(req.Prompt)
	if !slices.Contains(prompts, "login") {
		if c, err := r.Cookie(sessionCookie); err == nil {
			i.mu.Lock()
			now := i.clock()
			var code string
			if _, live := i.liveSession(c.Value, now); live {
				code = i.grantCode(req, c.Value, now)
			}
			iss := i.realmURL()
			i.mu.Unlock()
			if code != "" {
				redirectCode(w, r, req, code, c.Value, iss)
				return
			}
		}
	}
	if slices.Contains(prompts, "none") {
		redirectError(w, r, req, "login_required")
		return
	}
	i.mu.Lock()
	personas := slices.Clone(i.personas)
	i.mu.Unlock()
	i.page(w, http.StatusOK, "", req, personas)
}

// grantCode issues a code for the live session sid; i.mu must be held.
func (i *Issuer) grantCode(req authRequest, sid string, now time.Time) string {
	code := randomToken()
	i.codes[code] = grant{persona: i.sessions[sid].persona, redirect: req.RedirectURI, challenge: req.Challenge, nonce: req.Nonce,
		session: sid, openid: slices.Contains(strings.Fields(req.Scope), "openid"), expires: now.Add(codeLifetime)}
	return code
}

// redirectCode sends the code back to the client.
func redirectCode(w http.ResponseWriter, r *http.Request, req authRequest, code, sid, iss string) {
	redirect(w, r, req.RedirectURI, url.Values{"code": {code}, "state": {req.State}, "session_state": {sid}, "iss": {iss}})
}

// redirectError sends the error back to the registered redirect URI.
func redirectError(w http.ResponseWriter, r *http.Request, req authRequest, code string) {
	redirect(w, r, req.RedirectURI, url.Values{"error": {code}, "state": {req.State}})
}

func redirect(w http.ResponseWriter, r *http.Request, to string, params url.Values) {
	u, err := url.Parse(to)
	if err != nil {
		http.Error(w, "URI de redirection invalide", http.StatusBadRequest)
		return
	}
	q := u.Query()
	for k, vs := range params {
		if len(vs) == 1 && vs[0] != "" {
			q.Set(k, vs[0])
		}
	}
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusFound)
}

var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="fr">
<head><meta charset="utf-8"><title>JAZO — émetteur de développement</title></head>
<body>
<main>
<h1>Émetteur de développement JAZO</h1>
{{if .Message}}<p role="alert">{{.Message}}</p>{{end}}
{{if .Form}}<p>Serveur de développement : choisissez la personne sous laquelle vous connecter (aucun mot de passe).</p>
<form method="post" action="auth">
{{range .Hidden}}<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{end}}<ul>
{{range .Personas}}<li><button type="submit" name="persona" value="{{.ID}}">{{.ID}}</button> {{.Username}}{{if .Groups}} — groupes : {{range $n, $g := .Groups}}{{if $n}}, {{end}}{{$g}}{{end}}{{else}} — aucun groupe{{end}}</li>
{{else}}<li>Aucune personne déclarée.</li>
{{end}}</ul>
<p><button type="submit" name="action" value="deny">Refuser</button></p>
</form>{{end}}
</main>
</body>
</html>
`))

type hidden struct{ Name, Value string }

// page renders the sign-in page (personas given) or an error page. Its
// Content-Security-Policy lets the form post to the realm only, and the
// redirect that follows reach the registered redirect URIs.
func (i *Issuer) page(w http.ResponseWriter, status int, message string, req authRequest, personas []Persona) {
	data := struct {
		Message  string
		Form     bool
		Hidden   []hidden
		Personas []Persona
	}{Message: message, Form: personas != nil || (status == http.StatusOK && message == ""), Personas: personas}
	for _, h := range []hidden{
		{"response_type", req.ResponseType}, {"client_id", req.ClientID}, {"redirect_uri", req.RedirectURI},
		{"scope", req.Scope}, {"state", req.State}, {"nonce", req.Nonce}, {"code_challenge", req.Challenge},
		{"code_challenge_method", req.ChallengeMethod}, {"response_mode", req.ResponseMode},
	} {
		if h.Value != "" {
			data.Hidden = append(data.Hidden, h)
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; form-action 'self' "+strings.Join(i.webOrigins(), " ")+"; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, data)
}

// webOrigins are the origins of the registered redirect URIs.
func (i *Issuer) webOrigins() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	var out []string
	for _, s := range append(slices.Clone(i.redirects), i.logouts...) {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			if o := u.Scheme + "://" + u.Host; !slices.Contains(out, o) {
				out = append(out, o)
			}
		}
	}
	return out
}

func (i *Issuer) serveToken(w http.ResponseWriter, r *http.Request) {
	if o := r.Header.Get("Origin"); o != "" && slices.Contains(i.webOrigins(), o) {
		w.Header().Set("Access-Control-Allow-Origin", o)
		w.Header().Add("Vary", "Origin")
	}
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	i.mu.Lock()
	down := i.tokenDown
	i.mu.Unlock()
	if down {
		http.Error(w, "no healthy upstream", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		tokenError(w, http.StatusBadRequest, "invalid_request", "Unreadable form")
		return
	}
	f := r.PostForm
	if f.Get("client_id") != ClientID {
		tokenError(w, http.StatusUnauthorized, "invalid_client", "Invalid client or Invalid client credentials")
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	now := i.clock()
	switch f.Get("grant_type") {
	case "authorization_code":
		// The code is used up by any presentation, good or bad.
		g, ok := i.codes[f.Get("code")]
		delete(i.codes, f.Get("code"))
		var s *session
		switch {
		case !ok || !now.Before(g.expires):
			tokenError(w, http.StatusBadRequest, "invalid_grant", "Code not valid")
		case f.Get("redirect_uri") != g.redirect:
			tokenError(w, http.StatusBadRequest, "invalid_grant", "Incorrect redirect_uri")
		case f.Get("code_verifier") == "":
			tokenError(w, http.StatusBadRequest, "invalid_grant", "PKCE code verifier not specified")
		case !pkceMatches(f.Get("code_verifier"), g.challenge):
			tokenError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		default:
			if s, ok = i.liveSession(g.session, now); !ok {
				tokenError(w, http.StatusBadRequest, "invalid_grant", "Session not active")
				return
			}
			writeJSON(w, i.tokens(g.session, s, g.openid, g.nonce, now))
		}
	case "refresh_token":
		sid, ok := i.refresh[f.Get("refresh_token")]
		s, live := i.liveSession(sid, now)
		if !ok || !live {
			tokenError(w, http.StatusBadRequest, "invalid_grant", "Session not active")
			return
		}
		s.expires = now.Add(sessionLifetime)
		writeJSON(w, i.tokens(sid, s, true, "", now))
	default:
		tokenError(w, http.StatusBadRequest, "unsupported_grant_type", "Unsupported grant_type")
	}
}

// pkceMatches checks verifier against an S256 challenge, in constant time.
func pkceMatches(verifier, challenge string) bool {
	if !pkceRE.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(b64(sum[:])), []byte(challenge)) == 1
}

func tokenError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": description})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// serveLogout ends the session of the browser (cookie) and of id_token_hint,
// then redirects to post_logout_redirect_uri when it is registered.
func (i *Issuer) serveLogout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		i.page(w, http.StatusBadRequest, "Requête de déconnexion illisible.", authRequest{}, nil)
		return
	}
	to, client, hint := r.Form.Get("post_logout_redirect_uri"), r.Form.Get("client_id"), r.Form.Get("id_token_hint")
	i.mu.Lock()
	registered := slices.Contains(i.logouts, to)
	sid, hintOK := i.sessionOfHint(hint)
	i.mu.Unlock()
	if hint != "" && !hintOK {
		// Keycloak refuses an ID token it did not sign.
		i.page(w, http.StatusBadRequest, "Jeton d'identité invalide.", authRequest{}, nil)
		return
	}
	if client != "" && client != ClientID || to != "" && (!registered || client == "" && hint == "") {
		i.page(w, http.StatusBadRequest, "URI de retour après déconnexion inconnue.", authRequest{}, nil)
		return
	}
	i.mu.Lock()
	if c, err := r.Cookie(sessionCookie); err == nil {
		if s, ok := i.sessions[c.Value]; ok {
			s.ended = true
		}
	}
	if s, ok := i.sessions[sid]; ok {
		s.ended = true
	}
	i.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/realms/" + Realm + "/", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	if to != "" {
		redirect(w, r, to, url.Values{"state": {r.Form.Get("state")}})
		return
	}
	i.page(w, http.StatusOK, "Vous êtes déconnecté.", authRequest{}, nil)
}

// sessionOfHint returns the `sid` of an ID token signed by the current key
// and whether the token is such a token; i.mu must be held.
func (i *Issuer) sessionOfHint(token string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&i.key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims struct {
		SID string `json:"sid"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return "", false
	}
	return claims.SID, true
}

func (i *Issuer) serveKeys(w http.ResponseWriter, _ *http.Request) {
	i.mu.Lock()
	i.fetches++
	down, pub, kid := i.unavailable, i.key.PublicKey, i.kid
	i.mu.Unlock()
	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": kid,
		"n": b64(pub.N.Bytes()),
		"e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}
