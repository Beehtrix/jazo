#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Scénario C2 : partage d'un GPU par deux locataires (fractions KAI), montée en
# charge sous KEDA, réclamation entre files. À lancer sur le lab GPU
# (make lab-gpu-on), voir docs/lab.md et demo/c2/README.md.
#
#   demo/c2/scenario.sh              exécute le scénario
#   demo/c2/scenario.sh --dry-run    affiche les commandes sans toucher au cluster (DRY_RUN=1 aussi)
#
# Chaque étape est horodatée dans le fichier de mesures
# ($C2_OUT/measures-<horodatage>.tsv : date UTC, clé, valeur). Aucun secret n'est
# affiché : la clé de l'API du locataire va dans un fichier 0600 d'un répertoire
# temporaire (supprimé en sortie), lue par demo/traffic.py (--key-file) et par
# curl (-H @fichier) ; jamais sur une ligne de commande ni dans la sortie.
#
# Variables : C2_CLUSTER (jazo-lab), C2_KUBECONFIG (lab/out/kubeconfig),
# C2_BASE_URL (https://api.lab.jazo-groupe.fr/v1), C2_OUT (demo/c2/out),
# C2_TRAFFIC_RPS (6), C2_MAX_TOKENS (128), C2_JAZO (./bin/jazo),
# C2_MODEL (qwen2.5-7b-instruct-awq), C2_WAIT_MAX (1800 s par attente),
# C2_AUTOSCALE_WAIT (600 s : attente de la montée de KEDA à 2 réplicas, après
# quoi le script force 2 réplicas et continue), C2_DEADLINE_SECONDS (5400 :
# échéance globale du scénario ; le trafic dure aussi ce temps, jusqu'à l'étape 8),
# C2_KEEP_ON_FAILURE (1 : en cas d'échec, ne supprime pas les locataires).
# En cas d'échec, d'échéance ou de signal, les diagnostics sont écrits dans
# $C2_OUT/diag-<horodatage>/ avant tout nettoyage.
#
# HYPOTHÈSES à confirmer sur le lab (Tâche 6), repérées par « ASSUMPTION » :
# noms des DaemonSets DCGM / device plugin, nom du Service DCGM, clé
# nvidia.com/gpu de status.allocated des files KAI, pods de l'ordonnanceur KAI
# (choisis par leur nom dans l'espace kai-scheduler).
set -euo pipefail

dry=0
if [ "${1:-}" = "--dry-run" ] || [ "${DRY_RUN:-0}" = "1" ]; then dry=1; fi

cd "$(dirname "$0")/../.."
cluster="${C2_CLUSTER:-jazo-lab}"
kubeconfig="${C2_KUBECONFIG:-$PWD/lab/out/kubeconfig}"
base_url="${C2_BASE_URL:-https://api.lab.jazo-groupe.fr/v1}"
out_dir="${C2_OUT:-demo/c2/out}"
rps="${C2_TRAFFIC_RPS:-6}"
max_tokens="${C2_MAX_TOKENS:-128}"
jazo="${C2_JAZO:-./bin/jazo}"
model="${C2_MODEL:-qwen2.5-7b-instruct-awq}"
# Délai maximal d'attente d'une condition, en secondes.
wait_max="${C2_WAIT_MAX:-1800}"
# Attente de la montée de KEDA à 2 réplicas (étape 5) : à l'expiration, le
# script force 2 réplicas avec le CLI et continue (autoscale_triggered no).
autoscale_wait="${C2_AUTOSCALE_WAIT:-600}"
keep_on_failure="${C2_KEEP_ON_FAILURE:-0}"
# Échéance globale du scénario, en secondes : des attentes empilées ne gardent
# pas un GPU facturé allumé des heures ; à l'échéance, sortie en erreur avec
# diagnostics et nettoyage. Le trafic dure aussi ce temps : il ne s'arrête pas
# de lui-même avant la fin du scénario.
deadline="${C2_DEADLINE_SECONDS:-5400}"
started_at="$(date +%s)"

if [ "$dry" = 0 ]; then
	for c in kubectl python3 curl awk; do
		command -v "$c" >/dev/null || { echo "$c introuvable" >&2; exit 2; }
	done
	python3 -c 'import httpx' 2>/dev/null || { echo "le module Python httpx est absent (requis par demo/traffic.py) : pip3 install httpx" >&2; exit 2; }
	test -x "$jazo" || { echo "$jazo absent : lancer make build" >&2; exit 2; }
	test -s "$kubeconfig" || { echo "$kubeconfig absent : lancer make lab-apply" >&2; exit 2; }
fi

ns_a=tenant-equipe-a
ns_b=tenant-equipe-b
work="$(mktemp -d)"
chmod 700 "$work"
traffic_pid=""
cleaned=0
cleanup_failed=0
keep=0
scenario_ok=0 # 1 une fois toutes les étapes faites : seul le nettoyage reste
until_reason=""
fail_detail=""
diag_label=""
ts="$(date -u +%Y%m%dT%H%M%SZ)"
measures="$out_dir/measures-$ts.tsv"
diag_dir="$out_dir/diag-$ts"
[ "$dry" = 1 ] || { mkdir -p "$out_dir"; : >"$measures"; }

say() { printf '%s %s\n' "$(date -u +%H:%M:%S)" "$*"; }
warn() { printf '%s ATTENTION : %s\n' "$(date -u +%H:%M:%S)" "$*" >&2; }
measure() { # clé valeur
	if [ "$dry" = 1 ]; then say "mesure $1 (dry-run : non relevée)"; return 0; fi
	say "mesure $1 = $2"
	printf '%s\t%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" "$2" >>"$measures"
}
# run affiche la commande ; hors --dry-run l'exécute.
run() {
	say "+ $*"
	[ "$dry" = 1 ] || "$@"
}
jz() { run "$jazo" "$@" --cluster "$cluster"; }
kc() { kubectl --kubeconfig "$kubeconfig" --request-timeout=60s "$@"; }
now() { date +%s; }

# until_ok <message> <commande...> : réessaie toutes les 5 s jusqu'à wait_max
# (ou $UNTIL_MAX). La commande rend 0 (atteint), 1 (pas encore) ou 2 (échec
# définitif : inutile d'attendre). Échec : code 1 et until_reason = timeout,
# deadline, traffic ou fatal.
until_ok() {
	local msg="$1" limit="${UNTIL_MAX:-$wait_max}" start rc
	shift
	until_reason=""
	say "attente : $msg (au plus ${limit} s)"
	[ "$dry" = 1 ] && { say "  (dry-run) $*"; return 0; }
	start="$(now)"
	while :; do
		rc=0
		"$@" >/dev/null 2>&1 || rc=$?
		[ "$rc" = 0 ] && return 0
		if [ "$rc" = 2 ]; then
			until_reason=fatal
			echo "échec définitif pendant « $msg » : $fail_detail" >&2
			return 1
		fi
		if [ -n "$traffic_pid" ] && ! kill -0 "$traffic_pid" 2>/dev/null; then
			until_reason=traffic
			echo "le trafic s'est arrêté (voir $out_dir/traffic-$ts.log) : abandon de l'attente « $msg »" >&2
			return 1
		fi
		if [ $(($(now) - started_at)) -ge "$deadline" ]; then
			until_reason=deadline
			echo "échéance globale de ${deadline} s dépassée (C2_DEADLINE_SECONDS) pendant « $msg » : arrêt, nettoyage" >&2
			return 1
		fi
		if [ $(($(now) - start)) -ge "$limit" ]; then
			until_reason=timeout
			echo "délai dépassé (${limit} s) : $msg" >&2
			return 1
		fi
		sleep 5
	done
}

# ------------------------------------------------------------ diagnostics
# kcd : kubectl des diagnostics (court délai ; aucun Secret n'est lu).
kcd() { kubectl --kubeconfig "$kubeconfig" --request-timeout=30s "$@"; }
# dg <fichier> <commande...> : sortie dans $diag_dir/<étiquette>-<fichier>,
# tolérant aux échecs ; en --dry-run, affiche la commande.
dg() {
	local f="$1"
	shift
	say "+ $* > $diag_label-$f"
	[ "$dry" = 1 ] || "$@" >"$diag_dir/$diag_label-$f" 2>&1 || true
}
# Journaux des pods de l'ordonnanceur KAI : espace kai-scheduler
# (targetNamespace du HelmRelease), pods choisis par leur nom (ASSUMPTION :
# les étiquettes des pods sont celles du chart, non épinglées dans platform-core).
kai_scheduler_logs() {
	local p
	for p in $(kcd -n kai-scheduler get pods -o name | grep -i scheduler); do
		echo "== $p"
		kcd -n kai-scheduler logs "$p" --all-containers --tail=300
	done
}
dump_diag() { # étiquette
	diag_label="$1"
	say "diagnostics ($1) : $diag_dir"
	[ "$dry" = 1 ] || mkdir -p "$diag_dir"
	local ns
	for ns in "$ns_a" "$ns_b"; do
		dg "pods-wide-$ns.txt" kcd -n "$ns" get pods -o wide
		dg "pods-describe-$ns.txt" kcd -n "$ns" describe pods
		dg "events-$ns.txt" kcd -n "$ns" get events --sort-by=.lastTimestamp
	done
	dg modeldeployments.yaml kcd get modeldeployments.jazo.ai -A -o yaml
	dg kai-queues.yaml kcd get queues.scheduling.run.ai -o yaml
	dg qwen-a-scaledobject.yaml kcd -n "$ns_a" get scaledobject qwen-a -o yaml
	dg qwen-a-hpa.yaml kcd -n "$ns_a" get hpa -o yaml
	dg gpu-nodes-describe.txt kcd describe nodes -l nvidia.com/gpu.present=true
	dg kai-scheduler-pods.txt kcd -n kai-scheduler get pods -o wide
	dg kai-scheduler.log kai_scheduler_logs
	dg jazo-operator.log kcd -n jazo-product logs -l app.kubernetes.io/name=jazo-operator --tail=300
}

# ------------------------------------------------------- trafic, métriques
# traffic_summary : requêtes réussies et en erreur, d'après le journal du trafic.
traffic_summary() {
	local log="$out_dir/traffic-$ts.log" line=""
	[ "$dry" = 1 ] && return 0
	if [ -s "$log" ]; then
		line="$(sed -n 's/^terminé : \([0-9]*\) ok, \([0-9]*\) erreurs.*/\1 \2/p' "$log" | tail -1)"
		[ -n "$line" ] || line="$(sed -n 's/^\([0-9]*\) ok, \([0-9]*\) erreurs.*/\1 \2/p' "$log" | tail -1)"
	fi
	if [ -n "$line" ]; then
		measure traffic_ok "${line% *}"
		measure traffic_errors "${line#* }"
		if [ "${line% *}" -eq 0 ] || [ "${line% *}" -lt "${line#* }" ]; then
			warn "trafic peu fiable : ${line% *} requête(s) réussie(s) pour ${line#* } en erreur (voir $log) ; les mesures de charge sont à interpréter avec prudence."
		fi
	else
		measure traffic_ok NA
		measure traffic_errors NA
	fi
}
# stop_traffic : arrête le trafic (TERM : il écrit son bilan), puis relève ses erreurs.
stop_traffic() {
	[ -n "$traffic_pid" ] || return 0
	local pid="$traffic_pid" i
	traffic_pid=""
	kill -TERM "$pid" 2>/dev/null || true
	for i in 1 2 3 4 5 6 7 8 9 10; do
		kill -0 "$pid" 2>/dev/null || break
		sleep 1
	done
	kill -KILL "$pid" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
	traffic_summary
}
stop_port_forward() {
	if [ -s "$work/pf.pid" ]; then
		kill "$(cat "$work/pf.pid")" 2>/dev/null || true
		: >"$work/pf.pid"
	fi
}

cleanup() {
	# Not interruptible on any path (success path included): a Ctrl-C must
	# not leave billed tenants behind. A second call returns at once.
	trap '' INT TERM
	[ "$cleaned" = 1 ] && return
	cleaned=1
	stop_traffic
	stop_port_forward
	if [ "$keep" = 1 ]; then
		cat >&2 <<EOF

ATTENTION : C2_KEEP_ON_FAILURE=1 : les locataires equipe-a et equipe-b sont conservés.
Restent en cours, et facturés tant que le pool GPU est allumé : les deux
locataires, leurs ModelDeployment et leurs pods vLLM sur le nœud GPU, la clé c2
du locataire equipe-a. Diagnostics : $diag_dir
Pour tout supprimer :
  $jazo tenant delete equipe-a --yes --cluster $cluster
  $jazo tenant delete equipe-b --yes --cluster $cluster
  make lab-gpu-off && make lab-destroy && make lab-verify-empty
EOF
	elif [ "$dry" = 0 ]; then
		say "nettoyage des locataires equipe-a et equipe-b"
		local t log
		for t in equipe-a equipe-b; do
			log="$work/delete-$t.log"
			if ! "$jazo" tenant delete "$t" --yes --cluster "$cluster" >"$log" 2>&1; then
				# Un locataire déjà absent n'est pas un échec du nettoyage.
				grep -q "locataire inconnu" "$log" && continue
				cleanup_failed=1
				cat >&2 <<EOF

ÉCHEC DU NETTOYAGE : le locataire $t n'a pas été supprimé ; ses pods GPU peuvent
tourner encore et être facturés. Sortie de la commande :
$(tail -n 5 "$log")
Supprimez-le à la main :
  $jazo tenant delete $t --yes --cluster $cluster
puis : make lab-gpu-off && make lab-destroy && make lab-verify-empty
EOF
			fi
		done
	else
		say "+ $jazo tenant delete equipe-a --yes --cluster $cluster"
		say "+ $jazo tenant delete equipe-b --yes --cluster $cluster"
	fi
	rm -rf "$work"
}
on_exit() {
	local rc=$?
	# Rien ne doit interrompre les diagnostics ni le nettoyage : un second
	# Ctrl-C ne laisse pas de pods facturés.
	trap '' INT TERM
	if [ "$rc" != 0 ] && [ "$scenario_ok" = 0 ]; then
		echo "échec du scénario (code $rc) : diagnostics avant nettoyage" >&2
		stop_traffic
		dump_diag failure || true
		[ "$keep_on_failure" = 1 ] && keep=1
	fi
	cleanup
	# Le code de sortie reste non nul si le nettoyage a échoué.
	if [ "$rc" = 0 ] && [ "$cleanup_failed" = 1 ]; then exit 1; fi
}
# Une interruption sort du script ; le piège EXIT diagnostique et nettoie une
# seule fois. Le script ne reprend jamais après Ctrl-C et ne recrée rien de facturé.
trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

pods_of() { kc -n "$1" get pods -l "jazo.ai/model=$2" -o name 2>/dev/null; }
ready_replicas() { kc -n "$1" get deploy "$2" -o jsonpath='{.status.readyReplicas}' 2>/dev/null | awk '{v=$1} END {print v+0}'; }
desired_replicas() { kc -n "$1" get deploy "$2" -o jsonpath='{.spec.replicas}' 2>/dev/null | awk '{v=$1} END {print v+0}'; }
# phase_is <espace> <nom> <phase> : 0 si atteinte, 2 si le ModelDeployment est
# en phase Failed (inutile d'attendre), 1 sinon.
phase_is() {
	local p
	p="$(kc -n "$1" get modeldeployment "$2" -o jsonpath='{.status.phase}' 2>/dev/null)" || return 1
	[ "$p" = "$3" ] && return 0
	if [ "$p" = Failed ] && [ "$3" != Failed ]; then
		fail_detail="$(kc -n "$1" get modeldeployment "$2" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}{": "}{.status.conditions[?(@.type=="Ready")].message}' 2>/dev/null || true)"
		return 2
	fi
	return 1
}
# live_pods <espace> <nom> : pods d'un modèle hors pods en cours de suppression, un par ligne, triés.
live_pods() {
	kc -n "$1" get pods -l "jazo.ai/model=$2" --no-headers -o custom-columns=NAME:.metadata.name,DEL:.metadata.deletionTimestamp |
		awk '$2 == "<none>" {print $1}' | sort
}

# fetch_metrics <espace> <pod> : métriques du pod vLLM. D'abord le proxy de
# l'API Kubernetes ; sinon un kubectl port-forward éphémère sur un port local
# libre, arrêté aussitôt (et par cleanup si le script est interrompu).
fetch_metrics() {
	local body port i
	if body="$(kc get --raw "/api/v1/namespaces/$1/pods/$2:8000/proxy/metrics" 2>/dev/null)" && grep -q '^vllm:' <<<"$body"; then
		printf '%s\n' "$body"
		return 0
	fi
	port="$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')" || return 1
	kubectl --kubeconfig "$kubeconfig" -n "$1" port-forward "pod/$2" "$port:8000" >/dev/null 2>&1 &
	echo $! >"$work/pf.pid"
	for i in 1 2 3 4 5 6 7 8 9 10; do
		if body="$(curl -fsS --max-time 5 "http://127.0.0.1:$port/metrics" 2>/dev/null)" && grep -q '^vllm:' <<<"$body"; then
			stop_port_forward
			printf '%s\n' "$body"
			return 0
		fi
		sleep 1
	done
	stop_port_forward
	return 1
}
# gen_tokens <espace> <pod> : compteur vllm:generation_tokens_total d'un pod ;
# « NA » (avec un avertissement) quand il est illisible, jamais 0.
gen_tokens() {
	local body v
	if ! body="$(fetch_metrics "$1" "$2")"; then
		warn "métriques illisibles pour $1/$2 (proxy de l'API puis port-forward) : mesure NA"
		echo NA
		return 0
	fi
	v="$(printf '%s\n' "$body" | awk '/^vllm:generation_tokens_total/ {s += $NF; n++} END {if (n) printf "%d", s}')"
	if [ -z "$v" ]; then
		warn "vllm:generation_tokens_total absent des métriques de $1/$2 : mesure NA"
		echo NA
		return 0
	fi
	echo "$v"
}
is_number() { [[ "$1" =~ ^[0-9]+$ ]]; }

# ---------------------------------------------------------------- 1. nœud GPU
say "étape 1 : nœud GPU prêt"
gpu_node_ready() {
	kc get nodes -l nvidia.com/gpu.present=true \
		-o jsonpath='{range .items[*]}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' | grep -qx True
}
if [ "$dry" = 1 ]; then
	say "+ kubectl get nodes -l nvidia.com/gpu.present=true (un nœud Ready attendu)"
else
	until_ok "un nœud GPU Ready (make lab-gpu-on)" gpu_node_ready
	kc get nodes -l nvidia.com/gpu.present=true \
		-o custom-columns=NOEUD:.metadata.name,GPU:.status.allocatable.nvidia\\.com/gpu,PRODUIT:.metadata.labels.nvidia\\.com/gpu\\.product
fi
measure "gpu_node_ready" "ok"

# --------------------------------------------------------------- 2. locataires
say "étape 2 : locataires equipe-a et equipe-b, quota GPU 0.5 chacun"
jz tenant create equipe-a --gpu-quota 0.5
jz tenant create equipe-b --gpu-quota 0.5
measure "tenants_created" "2"

# ---------------------------------------------------- 3. déploiement, délai
# deploy <locataire> <nom> <alias> [options de jazo model deploy] : relancer la
# commande avec le même nom met le ModelDeployment à jour (server-side apply).
deploy() {
	local t0 t1 t="$1" n="$2" a="$3"
	shift 3
	t0="$(now)"
	jz model deploy "$model" --tenant "$t" --name "$n" --alias "$a" --gpu-fraction 0.5 "$@"
	if [ "$dry" = 0 ]; then
		until_ok "$n Running" phase_is "tenant-$t" "$n" Running
	fi
	t1="$(now)"
	measure "deploy_to_running_seconds_$n" "$((t1 - t0))"
}
say "étape 3 : qwen-a (chat-a, max 2, cible 2 requêtes en cours par réplica) et qwen-b (chat-b, max 1), 0.5 GPU chacun"
deploy equipe-a qwen-a chat-a --max 2 --queue-target 2
deploy equipe-b qwen-b chat-b --max 1

# -------------------------------------------- 4. même GPU, mémoire par processus
say "étape 4 : les deux instances partagent-elles le même GPU ?"
same_gpu_report() {
	local na nb
	na="$(kc -n "$ns_a" get pods -l jazo.ai/model=qwen-a -o jsonpath='{.items[0].spec.nodeName}')"
	nb="$(kc -n "$ns_b" get pods -l jazo.ai/model=qwen-b -o jsonpath='{.items[0].spec.nodeName}')"
	measure "node_qwen_a" "$na"
	measure "node_qwen_b" "$nb"
	[ "$na" = "$nb" ] || { say "ATTENTION : nœuds différents ($na, $nb)"; return 1; }
	# ASSUMPTION : nvidia-smi est présent dans un pod du GPU Operator de
	# Kapsule (DaemonSet dcgm-exporter du chart, sinon device plugin de kube-system).
	local pod smi=""
	for sel in "jazo-monitoring app.kubernetes.io/name=dcgm-exporter" "kube-system app=nvidia-device-plugin-daemonset" "kube-system app=nvidia-dcgm-exporter"; do
		set -- $sel
		pod="$(kc -n "$1" get pods -l "$2" --field-selector "spec.nodeName=$na" -o name 2>/dev/null | head -1)"
		[ -n "$pod" ] || continue
		if smi="$(kc -n "$1" exec "$pod" -- nvidia-smi --query-compute-apps=gpu_uuid,pid,used_memory --format=csv,noheader 2>/dev/null)" && [ -n "$smi" ]; then
			say "processus GPU (uuid, pid, mémoire) vus dans $1/$pod :"
			printf '%s\n' "$smi"
			local uuids
			uuids="$(printf '%s\n' "$smi" | awk -F', ' '{print $1}' | sort -u | wc -l | tr -d ' ')"
			measure "gpu_processes" "$(printf '%s\n' "$smi" | wc -l | tr -d ' ')"
			measure "distinct_gpu_uuids" "$uuids"
			return 0
		fi
	done
	# Repli : mémoire utilisée du GPU d'après les métriques DCGM 4.9.0
	# (ASSUMPTION : Service jazo-monitoring/dcgm-exporter, port 9400).
	say "nvidia-smi indisponible : repli sur les métriques DCGM du nœud $na"
	if kc get --raw "/api/v1/namespaces/jazo-monitoring/services/dcgm-exporter:9400/proxy/metrics" 2>/dev/null |
		grep -E '^DCGM_FI_DEV_FB_(USED|FREE)_BYTES' | grep "hostname=\"$na\""; then
		return 0
	fi
	say "mémoire par processus indisponible : mesure à relever à la main (voir demo/c2/README.md)"
	return 0
}
if [ "$dry" = 1 ]; then
	say "+ kubectl -n $ns_a get pods -l jazo.ai/model=qwen-a (nœud), idem $ns_b"
	say "+ kubectl exec <pod DCGM du nœud> -- nvidia-smi --query-compute-apps=gpu_uuid,pid,used_memory --format=csv,noheader"
	say "+ repli : métriques DCGM_FI_DEV_FB_USED_BYTES / DCGM_FI_DEV_FB_FREE_BYTES du service DCGM"
else
	same_gpu_report || true
fi

# --------------------------------------------- 5. trafic sur chat-a : KEDA à 2
say "étape 5 : trafic sur chat-a jusqu'à dépasser queueTarget (KEDA demande 2 réplicas)"
key_file="$work/equipe-a.key"
hdr_file="$work/auth.hdr"
if [ "$dry" = 1 ]; then
	say "+ $jazo key create c2 --tenant equipe-a --cluster $cluster   (clé écrite dans un fichier 0600, jamais affichée)"
else
	( umask 077; "$jazo" key create c2 --tenant equipe-a --cluster "$cluster" | head -n 1 >"$key_file" )
	( umask 077; printf 'Authorization: Bearer %s\n' "$(cat "$key_file")" >"$hdr_file" )
fi
pod_a1=""
tok0=NA
t_tok0="$(now)"
if [ "$dry" = 0 ]; then
	pod_a1="$(pods_of "$ns_a" qwen-a | head -1 | sed 's|^pod/||')" || pod_a1=""
	tok0="$(gen_tokens "$ns_a" "$pod_a1")"
	t_tok0="$(now)"
fi
t_traffic="$(now)"
# Le trafic dure autant que l'échéance globale : il ne s'arrête que par
# stop_traffic (étape 8 ou nettoyage). Les erreurs ponctuelles pendant une
# réclamation sont tolérées et comptées (traffic_errors).
say "+ python3 demo/traffic.py --cluster $cluster --base-url $base_url --model chat-a --key-file <fichier 0600> --rps $rps --max-tokens $max_tokens --duration $deadline --tolerate-errors"
if [ "$dry" = 0 ]; then
	python3 demo/traffic.py --cluster "$cluster" --base-url "$base_url" --model chat-a \
		--key-file "$key_file" --rps "$rps" --max-tokens "$max_tokens" --duration "$deadline" \
		--tolerate-errors >"$out_dir/traffic-$ts.log" 2>&1 &
	traffic_pid=$!
fi
two_desired() { [ "$(desired_replicas "$ns_a" qwen-a)" = 2 ]; }
if [ "$dry" = 1 ]; then
	say "+ (repli si KEDA n'a pas demandé 2 réplicas après ${autoscale_wait} s) $jazo model deploy $model --tenant equipe-a --name qwen-a --alias chat-a --gpu-fraction 0.5 --queue-target 2 --min 2 --max 2 --cluster $cluster"
fi
if UNTIL_MAX="$autoscale_wait" until_ok "KEDA demande 2 réplicas pour qwen-a" two_desired; then
	measure "autoscale_triggered" "yes"
	measure "keda_scale_to_2_seconds" "$(($(now) - t_traffic))"
else
	# Seule l'expiration de l'attente de KEDA déclenche le repli ; un trafic
	# arrêté, l'échéance globale ou une phase Failed restent des échecs.
	[ "$until_reason" = timeout ] || exit 1
	warn "KEDA n'a pas demandé 2 réplicas en ${autoscale_wait} s : le signal d'autoscaling n'a pas réagi à cette charge. Repli : 2 réplicas forcés avec le CLI (--min 2 --max 2), le scénario continue (étapes 6 et 7)."
	measure "autoscale_triggered" "no"
	jz model deploy "$model" --tenant equipe-a --name qwen-a --alias chat-a --gpu-fraction 0.5 --queue-target 2 --min 2 --max 2
	until_ok "qwen-a à 2 réplicas demandés (forcés)" two_desired
fi
if [ "$dry" = 0 ]; then
	sleep 30
	# Le trafic doit réussir : avec --tolerate-errors, un chemin cassé (clé,
	# modèle refusé, passerelle) ferait sinon « réussir » le scénario sans charge.
	traffic_ok_now="$(sed -n 's/^\([0-9]*\) ok, \([0-9]*\) erreurs.*/\1/p' "$out_dir/traffic-$ts.log" 2>/dev/null | tail -1)"
	if [ -z "$traffic_ok_now" ] || [ "$traffic_ok_now" = 0 ]; then
		echo "le trafic ne réussit aucune requête après 30 s (${traffic_ok_now:+0 requête réussie}${traffic_ok_now:-aucune ligne de progression} ; voir $out_dir/traffic-$ts.log) : abandon, diagnostics et nettoyage" >&2
		exit 1
	fi
	ready="$(ready_replicas "$ns_a" qwen-a)" || ready=NA
	pending="$(kc -n "$ns_a" get pods -l jazo.ai/model=qwen-a --field-selector status.phase=Pending -o name | wc -l | tr -d ' ')" || pending=NA
	measure "qwen_a_ready_replicas_gpu_full" "$ready"
	measure "qwen_a_pending_pods_gpu_full" "$pending"
	{ [ "$ready" = 1 ] && is_number "$pending" && [ "$pending" -ge 1 ]; } || say "ATTENDU : 1 réplica prêt et 1 en attente (GPU plein) ; vu $ready prêt(s), $pending en attente"
	# Débit par instance sous charge, un seul réplica de A actif.
	tok1="$(gen_tokens "$ns_a" "$pod_a1")"
	secs=$(($(now) - t_tok0))
	if is_number "$tok0" && is_number "$tok1" && [ "$secs" -gt 0 ]; then
		measure "tokens_per_second_qwen_a_1replica" "$(awk -v a="$tok0" -v b="$tok1" -v s="$secs" 'BEGIN{printf "%.1f", (b-a)/s}')"
	else
		measure "tokens_per_second_qwen_a_1replica" "NA"
	fi
fi

# ----------------------- 6. suppression de chat-b : le 2e réplica de A démarre
say "étape 6 : suppression de qwen-b, le second réplica de A démarre (hors quota)"
t6="$(now)"
jz model delete qwen-b --tenant equipe-b
two_ready() { [ "$(ready_replicas "$ns_a" qwen-a)" = 2 ]; }
until_ok "qwen-a à 2 réplicas prêts" two_ready
measure "qwen_a_second_replica_ready_seconds" "$(($(now) - t6))"

# ---------------- 7. redéploiement de chat-b : KAI reprend 0,5 GPU à A (D14)
say "étape 7 : redéploiement de qwen-b, KAI reprend 0,5 GPU à A (réclamation entre files)"
desired_before=NA
ready_before=NA
pods_before=""
if [ "$dry" = 0 ]; then
	desired_before="$(desired_replicas "$ns_a" qwen-a)" || desired_before=NA
	ready_before="$(ready_replicas "$ns_a" qwen-a)" || ready_before=NA
	pods_before="$(live_pods "$ns_a" qwen-a)" || pods_before=NA
	measure "qwen_a_desired_replicas_before_b" "$desired_before"
	measure "qwen_a_ready_replicas_before_b" "$ready_before"
fi
t7="$(now)"
# jazo model deploy rend la main une fois Ready=True (appliqué et enregistré,
# au plus 60 s), pas quand le modèle sert : phase_is Running attend la suite.
jz model deploy "$model" --tenant equipe-b --name qwen-b --alias chat-b --gpu-fraction 0.5 --max 1
if [ "$dry" = 0 ]; then
	until_ok "qwen-b Running" phase_is "$ns_b" qwen-b Running
fi
t7_end="$(now)"
measure "qwen_b_running_seconds" "$((t7_end - t7))"
if [ "$dry" = 0 ]; then
	sleep 15 # le ReplicaSet de A recrée le pod évincé, qui reste Pending
	desired_after="$(desired_replicas "$ns_a" qwen-a)" || desired_after=NA
	ready_after="$(ready_replicas "$ns_a" qwen-a)" || ready_after=NA
	pods_after="$(live_pods "$ns_a" qwen-a)" || pods_after=NA
	pending_pods="$(kc -n "$ns_a" get pods -l jazo.ai/model=qwen-a --field-selector status.phase=Pending -o name | sed 's|^pod/||' | paste -sd, -)" || pending_pods=NA
	if [ "$pods_before" = NA ] || [ "$pods_after" = NA ]; then
		evicted=NA
	else
		evicted="$(comm -23 <(printf '%s\n' "$pods_before") <(printf '%s\n' "$pods_after") | paste -sd, -)" || evicted=NA
	fi
	measure "qwen_a_desired_replicas_after_b" "$desired_after"
	measure "qwen_a_ready_replicas_after_b" "$ready_after"
	measure "qwen_a_pending_pods_after_b" "${pending_pods:-aucun}"
	measure "qwen_b_ready_after_reclaim" "$(ready_replicas "$ns_b" qwen-b)"
	measure "qwen_a_evicted_pods" "${evicted:-aucun}"
	# Preuve de l'éviction : événements de l'espace de A, lignes brutes gardées
	# dans le répertoire de diagnostics (celles du pod évincé en tête).
	mkdir -p "$diag_dir"
	kc -n "$ns_a" get events --sort-by=.lastTimestamp >"$diag_dir/reclaim-events-$ns_a.txt" 2>&1 || true
	: >"$diag_dir/reclaim-evicted-pod-events.txt"
	for p in $([ "$evicted" = NA ] || echo "${evicted//,/ }"); do
		grep -F "$p" "$diag_dir/reclaim-events-$ns_a.txt" >>"$diag_dir/reclaim-evicted-pod-events.txt" || true
	done
	measure "qwen_a_eviction_event_lines" "$(wc -l <"$diag_dir/reclaim-evicted-pod-events.txt" | tr -d ' ')"
	# Une réclamation laisse A à 2 réplicas souhaités (1 prêt, 1 Pending) ; si les
	# réplicas souhaités ont baissé, c'est la fin de la charge ou la baisse de
	# KEDA, pas KAI.
	if [ "$desired_before" = 2 ] && [ "$desired_after" = 2 ] && is_number "$ready_before" && is_number "$ready_after" && [ "$ready_after" -lt "$ready_before" ]; then
		measure "reclaim_valid" "yes"
		measure "reclaim_seconds" "$((t7_end - t7))"
	else
		measure "reclaim_valid" "no"
		warn "réclamation non démontrée : réplicas souhaités de qwen-a $desired_before -> $desired_after, prêts $ready_before -> $ready_after. Cette durée n'est pas une mesure de réclamation KAI (reclaim_seconds non relevé)."
	fi
else
	measure "reclaim_valid" "-"
	measure "reclaim_seconds" "-"
fi
# Mêmes diagnostics qu'en cas d'échec, une fois, pour le rapport.
dump_diag success

# --------------------------------------------------------------- 8. mesures
say "étape 8 : mesures finales, arrêt du trafic, nettoyage"
if [ "$dry" = 0 ]; then
	# Latence p95 d'un appel court sur chat-a (20 appels séquentiels).
	: >"$work/lat.txt"
	for _ in $(seq 20); do
		curl -sS --cacert "${JAZO_HOME:-$HOME/.jazo}/clusters/$cluster/ca.crt" -o /dev/null \
			-w '%{time_total}\n' -H @"$hdr_file" -H 'Content-Type: application/json' \
			-d '{"model":"chat-a","max_tokens":32,"messages":[{"role":"user","content":"Dis bonjour."}]}' \
			"$base_url/chat/completions" >>"$work/lat.txt" || true
	done
	measure "latency_p95_seconds_chat_a" "$(sort -n "$work/lat.txt" | awk '{a[NR]=$1} END {if (NR) {i=int(NR*0.95+0.999); if (i>NR) i=NR; print a[i]} else print "n/a"}')"
	for p in $(pods_of "$ns_a" qwen-a | sed 's|^pod/||'); do
		measure "generation_tokens_total_$p" "$(gen_tokens "$ns_a" "$p")"
	done
	for p in $(pods_of "$ns_b" qwen-b | sed 's|^pod/||'); do
		measure "generation_tokens_total_$p" "$(gen_tokens "$ns_b" "$p")"
	done
	stop_traffic
	"$jazo" status --cluster "$cluster" | tee "$out_dir/status-$ts.txt" | sed -n '/^GPU/,/^Modèles déployés/p' || true
else
	say "+ arrêt du trafic (TERM), relevé de traffic_ok et traffic_errors"
fi
scenario_ok=1
cleanup
if [ "$cleanup_failed" = 1 ]; then exit 1; fi
say "terminé ; mesures : $measures"
