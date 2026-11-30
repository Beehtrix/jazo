#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Parcours complet du lab Scaleway (profil cloud), chronométré :
#
#   make lab-apply → make build → jazo preflight → make lab-install →
#   jazo status → jazo verify --full (la recette d'un client : état local,
#   cluster, Flux, certificats, opérateur, modèles, IP du répartiteur, chaîne
#   TLS, appel chat public, Keycloak, Grafana, SSO, interface de chat,
#   console, journal d'audit, puis l'aller-retour locataire, clé, appel,
#   révocation et suppression) → demo/traffic.py 60 s → make lab-upgrade
#   (« déjà à jour ») → rapport JSON lab/out/report.json → make lab-destroy →
#   make lab-verify-empty.
#
# Les contrôles de la plateforme sont ceux de jazo verify : son rapport est
# gardé dans lab/out/verify.json et chacun de ses contrôles devient une
# entrée de « checks » dans lab/out/report.json. Un contrôle en échec
# n'arrête pas le parcours (trafic et mise à niveau sont joués), il le fait
# échouer à la fin.
#
# make lab-destroy met de côté l'état local du cluster
# (~/.jazo/clusters/jazo-lab.destroyed-<horodatage>) : le parcours suivant
# repart d'un état propre, ce que ce script vérifie en fin de destruction.
#
# Le lab est détruit à la fin, en succès comme en échec (trap), sauf
# LAB_E2E_KEEP=1 (à détruire ensuite à la main : make lab-destroy).
#
# Aucun secret n'est affiché ni écrit dans les rapports : les identifiants de
# l'application sont chargés dans un sous-shell, jazo verify n'affiche ni la
# clé d'administration ni la clé temporaire de son aller-retour, et le
# générateur de trafic reçoit la clé d'administration par son environnement.
#
# Variables : LAB_E2E_KEEP (0), LAB_E2E_TRAFFIC (60, secondes),
# LAB_E2E_INSTALL_MAX (3600, secondes), LAB_CREDS (~/.jazo/lab/app-credentials).
set -euo pipefail

cd "$(dirname "$0")/.."
root="$PWD"
out="$root/lab/out"
report="$out/report.json"
creds="${LAB_CREDS:-$HOME/.jazo/lab/app-credentials}"
cluster="jazo-lab"
state_dir="${JAZO_HOME:-$HOME/.jazo}/clusters/$cluster"
keep="${LAB_E2E_KEEP:-0}"
traffic="${LAB_E2E_TRAFFIC:-60}"
install_max="${LAB_E2E_INSTALL_MAX:-3600}"

# jq : rapport ; kubectl : versions et révision du rapport ; python3 : trafic.
for c in jq kubectl python3; do
	command -v "$c" >/dev/null || { echo "$c introuvable" >&2; exit 2; }
done
test -s "$creds" || { echo "$creds absent : lancer make lab-bootstrap" >&2; exit 2; }

work="$(mktemp -d)"
chmod 700 "$work"
steps="$work/steps.jsonl"
checks="$work/checks.jsonl"
: >"$steps"
: >"$checks"
started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
t0="$(date +%s)"
status="failed"

finish() {
	local rc=$?
	rm -rf "$work"
	if [[ "$keep" != "1" ]]; then
		echo "==> Destruction du lab (LAB_E2E_KEEP=1 pour le garder)"
		local d0
		d0="$(date +%s)"
		make --no-print-directory lab-destroy || make --no-print-directory lab-destroy || rc=1
		echo "    lab-destroy : $(($(date +%s) - d0)) s"
		if [[ -d "$state_dir" ]]; then
			echo "    ÉCHEC état local $state_dir non mis de côté par make lab-destroy" >&2
			rc=1
		fi
		make --no-print-directory lab-verify-empty || rc=1
	else
		echo "==> LAB_E2E_KEEP=1 : le lab reste allumé (facturé) ; make lab-destroy && make lab-verify-empty en fin de session" >&2
	fi
	exit "$rc"
}
trap finish EXIT

# step <nom> <commande...> : exécute et chronomètre une étape.
step() {
	local name="$1"
	shift
	echo "==> $name"
	local s e
	s="$(date +%s)"
	"$@"
	e="$(date +%s)"
	echo "    $name : $((e - s)) s"
	jq -nc --arg n "$name" --argjson d "$((e - s))" '{name: $n, seconds: $d}' >>"$steps"
}

# check <nom> <ok:true|false> <détail> : consigne un contrôle.
check() {
	jq -nc --arg n "$1" --argjson ok "$2" --arg d "$3" '{name: $n, ok: $ok, detail: $d}' >>"$checks"
	if [[ "$2" == "true" ]]; then echo "    OK    $1 : $3"; else echo "    ÉCHEC $1 : $3" >&2; fi
}

# with_creds <commande...> : identifiants de l'application dans l'environnement
# de la commande seulement (SCW_SECRET_KEY = mot de passe du registre).
with_creds() {
	(
		set -a
		# shellcheck disable=SC1090
		. "$creds"
		set +a
		"$@"
	)
}

step lab-apply make --no-print-directory lab-apply
step build make --no-print-directory build

domain="$(sed -n 's/^domain: *//p' "$out/jazo.yaml")"
lb_ip="$(sed -n 's/^loadBalancerIP: *//p' "$out/jazo.yaml")"
export KUBECONFIG="$out/kubeconfig"

step preflight with_creds ./bin/jazo preflight --config "$out/jazo.yaml"
check preflight true "tous les contrôles cloud passent (dont registre : ping + identifiants nologin)"

install_start="$(date +%s)"
step install make --no-print-directory lab-install
install_s="$(($(date +%s) - install_start))"
if ((install_s < install_max)); then
	check install-duration true "${install_s} s (< ${install_max} s)"
else
	check install-duration false "${install_s} s (>= ${install_max} s)"
fi

# Recette : la commande qu'un client joue après son installation. Elle lit
# l'autorité de certification de l'état local (racines de staging du lab).
verify_run() {
	local rc=0 verdict="$work/verify.json"
	./bin/jazo status --cluster "$cluster"
	./bin/jazo verify --cluster "$cluster" --full --report "$verdict" || rc=$?
	if [[ ! -s "$verdict" ]]; then
		check verify false "jazo verify --full : code $rc, aucun rapport"
		return 0
	fi
	install -m 600 "$verdict" "$out/verify.json"
	# Avertissements et contrôles ignorés ne refusent pas la plateforme.
	jq -c '.results[] | {name, ok: (.level != "fail"), detail: (.level + " : " + .detail)}' "$verdict" >>"$checks"
	local summary
	summary="$(jq -r '"\(.results | length) contrôles, \([.results[] | select(.level == "warn")] | length) avertissement(s), \([.results[] | select(.level == "fail")] | length) échec(s), \([.results[] | select(.level == "skip")] | length) ignoré(s)"' "$verdict")"
	if ((rc == 0)) && jq -e '.ok and (.interrupted | not)' "$verdict" >/dev/null; then
		check verify true "plateforme recevable : $summary (lab/out/verify.json)"
	else
		check verify false "plateforme non recevable (code $rc) : $summary (lab/out/verify.json)"
	fi
}
step verify verify_run

traffic_run() {
	local summary
	summary="$(JAZO_API_KEY="$(cat "$state_dir/admin.key")" python3 demo/traffic.py --cluster "$cluster" \
		--base-url "https://api.$domain/v1" --duration "$traffic" | tail -1)"
	echo "    $summary"
	if [[ "$summary" == *" 0 erreurs"* ]]; then check traffic true "$summary"; else check traffic false "$summary"; fi
}
step traffic traffic_run

upgrade_run() {
	local log="$work/upgrade.log"
	make --no-print-directory lab-upgrade | tee "$log"
	if grep -q "déjà à jour" "$log"; then check upgrade true "déjà à jour"; else check upgrade false "pas « déjà à jour »"; fi
}
step upgrade upgrade_run

# Rapport : durées, versions, digests ; aucun secret.
revision="$(kubectl -n flux-system get kustomization jazo-root -o jsonpath='{.status.lastAppliedRevision}' 2>/dev/null || true)"
jq -n \
	--arg started "$started" \
	--argjson total "$(($(date +%s) - t0))" \
	--arg domain "$domain" \
	--arg lb_ip "$lb_ip" \
	--arg jazo "$(./bin/jazo version 2>/dev/null | head -1)" \
	--arg k8s "$(kubectl version -o json | jq -r .serverVersion.gitVersion)" \
	--arg nodes "$(kubectl get nodes -o json | jq -r '[.items[] | "\(.metadata.labels["node.kubernetes.io/instance-type"]) \(.status.nodeInfo.architecture)"] | join(", ")')" \
	--arg revision "$revision" \
	--arg operator_image "$(kubectl -n jazo-product get deploy jazo-operator -o jsonpath='{.spec.template.spec.containers[0].image}')" \
	--slurpfile steps "$steps" \
	--slurpfile checks "$checks" \
	'{started: $started, total_seconds: $total, domain: $domain, lb_ip: $lb_ip,
	  versions: {jazo: $jazo, kubernetes: $k8s, nodes: $nodes},
	  platform_core_revision: $revision, operator_image: $operator_image,
	  steps: $steps, checks: $checks}' >"$report"
chmod 600 "$report"
echo "Rapport : $report"
if jq -e '[.checks[] | select(.ok | not)] | length == 0' "$report" >/dev/null; then status="ok"; fi
[[ "$status" == "ok" ]] || { echo "Des contrôles ont échoué (voir $report)" >&2; exit 1; }
echo "Parcours du lab réussi."
