// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package flux

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"jazo.ai/platform/internal/kube"
)

const (
	certNameLabel  = "cert-manager.io/certificate-name"
	maxDiagMessage = 200
	listLimit      = 200
	// infraConfigsName is the Kustomization carrying the gateway Certificates.
	infraConfigsName = "infra-configs"
)

var (
	certificateGVR        = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	certificateRequestGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificaterequests"}
	orderGVR              = schema.GroupVersionResource{Group: "acme.cert-manager.io", Version: "v1", Resource: "orders"}
	challengeGVR          = schema.GroupVersionResource{Group: "acme.cert-manager.io", Version: "v1", Resource: "challenges"}

	clusterIssuerGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "clusterissuers"}
	issuerGVR        = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "issuers"}

	httpAuthCode = regexp.MustCompile(`\b(401|403)\b`)
)

// CertificateDiagnostics explains why the Certificates of a namespace are not
// Ready by reading their newest CertificateRequest, its Order and Challenge
// objects and the related Warning events. It is a diagnostic aid: it never
// reads Secrets, only reports what cert-manager wrote, and a failed read never
// breaks the wait.
type CertificateDiagnostics struct {
	ctx       context.Context
	c         *kube.Client
	namespace string
	reported  map[string]string
}

// NewCertificateDiagnostics returns diagnostics for the Certificates of namespace.
func NewCertificateDiagnostics(ctx context.Context, c *kube.Client, namespace string) *CertificateDiagnostics {
	return &CertificateDiagnostics{ctx: ctx, c: c, namespace: namespace, reported: map[string]string{}}
}

// Watch is a WaitReady poll hook: it does nothing (no API call) while the
// infra-configs Kustomization is Ready, and otherwise runs Check.
func (d *CertificateDiagnostics) Watch(statuses []Status, progress func(string)) error {
	for _, s := range statuses {
		if s.Kind == "Kustomization" && s.Name == infraConfigsName && s.Ready {
			return nil
		}
	}
	return d.Check(d.ctx, progress)
}

// snapshot holds one listing of every kind involved.
type snapshot struct {
	crs, orders, challenges []unstructured.Unstructured
	events                  []corev1.Event
	issuers                 map[string]issuerInfo
}

type issuerInfo struct{ acme, staging bool }

func (d *CertificateDiagnostics) list(ctx context.Context, gvr schema.GroupVersionResource, ns string) []unstructured.Unstructured {
	var ri dynamic.ResourceInterface = d.c.Dynamic.Resource(gvr)
	if ns != "" {
		ri = d.c.Dynamic.Resource(gvr).Namespace(ns)
	}
	l, err := ri.List(ctx, metav1.ListOptions{Limit: listLimit})
	if err != nil {
		return nil
	}
	return l.Items
}

// Check inspects the not Ready Certificates issued by an ACME issuer.
// progress receives at most one line per Certificate each time its reason
// changes. Only terminal failures (errored/invalid Order or Challenge, failed
// or denied CertificateRequest) and rate-limit messages return an error;
// pending and propagation states never do.
func (d *CertificateDiagnostics) Check(ctx context.Context, progress func(string)) error {
	certs, err := d.c.Dynamic.Resource(certificateGVR).Namespace(d.namespace).List(ctx, metav1.ListOptions{Limit: listLimit})
	if err != nil || len(certs.Items) == 0 {
		return nil // CRDs not installed yet, or nothing to explain
	}
	snap := snapshot{
		crs:        d.list(ctx, certificateRequestGVR, d.namespace),
		orders:     d.list(ctx, orderGVR, d.namespace),
		challenges: d.list(ctx, challengeGVR, d.namespace),
		issuers:    map[string]issuerInfo{},
	}
	for _, i := range d.list(ctx, clusterIssuerGVR, "") {
		snap.issuers["ClusterIssuer/"+i.GetName()] = issuerOf(&i)
	}
	for _, i := range d.list(ctx, issuerGVR, d.namespace) {
		snap.issuers["Issuer/"+i.GetName()] = issuerOf(&i)
	}
	if d.c.Typed != nil {
		if l, err := d.c.Typed.CoreV1().Events(d.namespace).List(ctx, metav1.ListOptions{Limit: listLimit}); err == nil {
			snap.events = l.Items
		}
	}
	for i := range certs.Items {
		cert := &certs.Items[i]
		if conditionStatus(cert, "Ready") == "True" {
			continue
		}
		iss := snap.issuers[issuerKey(cert)]
		if !iss.acme {
			continue // local CA or unknown issuer: nothing to explain here
		}
		reason, msg, terminal, rateLimited := snap.explain(cert)
		name := cert.GetName()
		if d.reported[name] != reason {
			d.reported[name] = reason
			if progress != nil {
				progress(fmt.Sprintf("certificat %s : %s : %s", name, reason, shorten(msg)))
			}
		}
		if hint := fatalACME(msg, terminal, rateLimited, iss.staging); hint != "" {
			return fmt.Errorf("certificat refusé par Let's Encrypt pour %s : %s\n%s",
				strings.Join(dnsNames(cert), ", "), shorten(msg), hint)
		}
	}
	return nil
}

func issuerKey(cert *unstructured.Unstructured) string {
	kind, _, _ := unstructured.NestedString(cert.Object, "spec", "issuerRef", "kind")
	name, _, _ := unstructured.NestedString(cert.Object, "spec", "issuerRef", "name")
	if kind == "" {
		kind = "Issuer"
	}
	return kind + "/" + name
}

func issuerOf(o *unstructured.Unstructured) issuerInfo {
	srv, found, _ := unstructured.NestedString(o.Object, "spec", "acme", "server")
	_, hasACME, _ := unstructured.NestedMap(o.Object, "spec", "acme")
	return issuerInfo{acme: found || hasACME, staging: strings.Contains(srv, "staging")}
}

// explain walks from the newest CertificateRequest of cert down to its Order
// and Challenges and the Warning events newer than that request. It returns a
// short reason, the most telling message, whether a terminal state was seen
// and whether any text is a rate-limit message.
func (s *snapshot) explain(cert *unstructured.Unstructured) (reason, msg string, terminal, rateLimited bool) {
	reason, msg = conditionReasonMsg(cert, "Ready")
	texts := []string{msg}

	var cr *unstructured.Unstructured
	for i := range s.crs {
		o := &s.crs[i]
		if o.GetLabels()[certNameLabel] != cert.GetName() && o.GetAnnotations()[certNameLabel] != cert.GetName() &&
			!ownedBy(o, "Certificate", cert.GetName()) {
			continue
		}
		if cr == nil || newerRequest(o, cr) {
			cr = o
		}
	}
	if cr != nil {
		names := map[string]bool{cr.GetName(): true}
		r, m := conditionReasonMsg(cr, "Ready")
		if m != "" || r != "" {
			reason, msg = "CertificateRequest "+r, m
			texts = append(texts, m)
		}
		if r == "Failed" || r == "Denied" || conditionStatus(cr, "Denied") == "True" {
			terminal = true
		}
		for i := range s.orders {
			o := &s.orders[i]
			if !ownedBy(o, "CertificateRequest", cr.GetName()) {
				continue
			}
			names[o.GetName()] = true
			st, _, _ := unstructured.NestedString(o.Object, "status", "state")
			why, _, _ := unstructured.NestedString(o.Object, "status", "reason")
			if st != "" {
				reason = "order " + st
			}
			if why != "" {
				msg = why
				texts = append(texts, why)
			}
			terminal = terminal || st == "errored" || st == "invalid"
			for j := range s.challenges {
				ch := &s.challenges[j]
				if !ownedBy(ch, "Order", o.GetName()) {
					continue
				}
				names[ch.GetName()] = true
				st, _, _ := unstructured.NestedString(ch.Object, "status", "state")
				why, _, _ := unstructured.NestedString(ch.Object, "status", "reason")
				if st != "" {
					reason = "challenge " + st
				}
				if why != "" {
					msg = why
					texts = append(texts, why)
				}
				terminal = terminal || st == "errored" || st == "invalid"
			}
		}
		created := cr.GetCreationTimestamp().Time
		for _, e := range s.events {
			if e.Type != "Warning" || !names[e.InvolvedObject.Name] {
				continue
			}
			if t := eventTime(e); !t.IsZero() && t.Before(created) {
				continue
			}
			texts = append(texts, e.Message)
		}
	}
	for _, t := range texts {
		if isRateLimit(t) {
			rateLimited = true
			msg = t
			break
		}
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "en attente"
	}
	return reason, msg, terminal, rateLimited
}

// newerRequest reports whether a has a higher certificate revision than b
// (creation time as a tie-breaker or when revisions are missing).
func newerRequest(a, b *unstructured.Unstructured) bool {
	ra, ea := strconv.Atoi(a.GetAnnotations()["cert-manager.io/certificate-revision"])
	rb, eb := strconv.Atoi(b.GetAnnotations()["cert-manager.io/certificate-revision"])
	if ea == nil && eb == nil && ra != rb {
		return ra > rb
	}
	return a.GetCreationTimestamp().After(b.GetCreationTimestamp().Time)
}

func eventTime(e corev1.Event) time.Time {
	t := e.LastTimestamp.Time
	if et := e.EventTime.Time; et.After(t) {
		t = et
	}
	if t.IsZero() {
		t = e.CreationTimestamp.Time
	}
	return t
}

func isRateLimit(msg string) bool {
	l := strings.ToLower(msg)
	for _, k := range []string{"ratelimited", "too many certificates", "too many failed authorizations", "too many new orders"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

// fatalACME returns a French hint when the failure is not transient: a rate
// limit in any state, or webhook authentication / unknown domain errors in a
// terminal state. Pending and DNS propagation never match.
func fatalACME(msg string, terminal, rateLimited, staging bool) string {
	l := strings.ToLower(msg)
	switch {
	case rateLimited:
		if staging {
			return "Indice : limite de débit atteinte même avec l'émetteur staging ; attendez la fin de la fenêtre de limitation."
		}
		return "Indice : limite de débit Let's Encrypt atteinte ; utilisez l'émetteur staging (JAZO_TLS_MODE=letsencrypt-staging) ou attendez la fin de la fenêtre."
	case !terminal:
		return ""
	case (strings.Contains(l, "webhook") || strings.Contains(l, "scaleway")) &&
		(strings.Contains(l, "unauthorized") || strings.Contains(l, "forbidden") || strings.Contains(l, "invalid credentials") || httpAuthCode.MatchString(l)):
		return "Indice : le webhook DNS-01 Scaleway refuse les identifiants ; vérifiez le Secret `scaleway-dns` (clé d'accès, clé secrète, droits DNS)."
	case strings.Contains(l, "nxdomain") || strings.Contains(l, "no such host"):
		return "Indice : le domaine est introuvable ; vérifiez les enregistrements DNS (la zone existe-t-elle chez Scaleway et le domaine pointe-t-il vers elle ?)."
	}
	return ""
}

func conditionStatus(o *unstructured.Unstructured, typ string) string {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, ci := range conds {
		if cm, ok := ci.(map[string]any); ok && cm["type"] == typ {
			s, _ := cm["status"].(string)
			return s
		}
	}
	return ""
}

func conditionReasonMsg(o *unstructured.Unstructured, typ string) (string, string) {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, ci := range conds {
		if cm, ok := ci.(map[string]any); ok && cm["type"] == typ {
			r, _ := cm["reason"].(string)
			m, _ := cm["message"].(string)
			return r, m
		}
	}
	return "", ""
}

func ownedBy(o *unstructured.Unstructured, kind, name string) bool {
	for _, r := range o.GetOwnerReferences() {
		if r.Kind == kind && r.Name == name {
			return true
		}
	}
	return false
}

func dnsNames(cert *unstructured.Unstructured) []string {
	names, _, _ := unstructured.NestedStringSlice(cert.Object, "spec", "dnsNames")
	if len(names) == 0 {
		return []string{cert.GetName()}
	}
	return names
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxDiagMessage {
		return string(r[:maxDiagMessage]) + "…"
	}
	return s
}
