#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Vérifie qu'aucune ressource facturable ne reste dans le projet Scaleway du
# lab après `make lab-destroy` : clusters, pools, instances, load balancers,
# IP flexibles, volumes, espaces de registre, réseaux privés, enregistrements
# DNS du domaine du lab (A et TXT _acme-challenge laissés par DNS-01). Le
# bucket d'état et les applications IAM sont attendus (lab/bootstrap) et
# seulement listés.
#
# Utilise la clé personnelle du profil scw courant. Sort en erreur (code 1) en
# listant ce qui reste.
#
# Variables : LAB_PROJECT_NAME (jazo-lab), LAB_DOMAIN (lab.jazo-groupe.fr),
# LAB_PARENT_DOMAIN (jazo-groupe.fr).
set -euo pipefail

project_name="${LAB_PROJECT_NAME:-jazo-lab}"
domain="${LAB_DOMAIN:-lab.jazo-groupe.fr}"
parent="${LAB_PARENT_DOMAIN:-jazo-groupe.fr}"

command -v scw >/dev/null || { echo "scw introuvable" >&2; exit 2; }
command -v jq >/dev/null || { echo "jq introuvable" >&2; exit 2; }

project_id="$(scw account project list name="$project_name" -o json | jq -r --arg n "$project_name" '[.[] | select(.name == $n)][0].id // empty')"
if [[ -z "$project_id" ]]; then
	echo "Projet « $project_name » absent : rien à vérifier."
	exit 0
fi
echo "Projet « $project_name » ($project_id)"

left=0
# check <libellé> <commande scw...> : la commande renvoie un tableau JSON ;
# chaque élément restant est listé par son nom (ou son adresse / identifiant).
check() {
	local label="$1"
	shift
	local out
	if ! out="$(scw "$@" -o json 2>&1)"; then
		echo "  ERREUR  $label : $out"
		left=1
		return
	fi
	local items
	items="$(jq -r '.[]? | "\(.name // .ip_address // .address // .id) (\(.id // "-"))"' <<<"$out")"
	if [[ -n "$items" ]]; then
		while IFS= read -r i; do echo "  RESTE   $label : $i"; done <<<"$items"
		left=1
	else
		echo "  vide    $label"
	fi
}

check "clusters Kapsule" k8s cluster list project-id="$project_id" region=all
for cid in $(scw k8s cluster list project-id="$project_id" region=all -o json | jq -r '.[].id'); do
	check "pools du cluster $cid" k8s pool list cluster-id="$cid" region=all
done
check "instances" instance server list project-id="$project_id" zone=all
check "load balancers" lb lb list project-id="$project_id" zone=all
check "IP flexibles (LB)" lb ip list project-id="$project_id" zone=all
check "IP flexibles (instances)" instance ip list project-id="$project_id" zone=all
check "volumes (instances)" instance volume list project-id="$project_id" zone=all
check "volumes (Block Storage)" block volume list project-id="$project_id" zone=all
check "espaces de registre" registry namespace list project-id="$project_id" region=all
check "réseaux privés" vpc private-network list project-id="$project_id" region=all

# Enregistrements du domaine du lab dans la zone parente (gratuits, mais ils
# pointeraient vers une IP rendue à Scaleway) : A de <sub> et *.<sub>, TXT
# _acme-challenge.<sub> laissés par un défi DNS-01 interrompu. Une erreur de
# lecture de la zone est une erreur, pas une zone vide.
if [[ -n "$domain" ]]; then
	sub="${domain%."$parent"}"
	if ! out="$(scw dns record list "$parent" -o json 2>&1)"; then
		echo "  ERREUR  DNS $parent : $out"
		left=1
	else
		records="$(jq -r --arg s "$sub" '.[]? | select(.name == $s or .name == ("*." + $s) or .name == ("_acme-challenge." + $s)) | "\(.name) \(.type) \(.data)"' <<<"$out")"
		if [[ -n "$records" ]]; then
			while IFS= read -r r; do echo "  RESTE   DNS $parent : $r"; done <<<"$records"
			left=1
		else
			echo "  vide    DNS $parent ($sub, *.$sub, _acme-challenge.$sub)"
		fi
	fi
fi

echo "Attendu (lab/bootstrap, coût ~0) :"
scw iam application list -o json | jq -r --arg p "$project_name" '.[] | select(.name == $p or .name == ($p + "-dns") or .name == ($p + "-pull")) | "  attendu application IAM : \(.name)"'
# Le bucket appartient au projet du lab : il n'est visible qu'avec la clé de
# l'application (projet par défaut jazo-lab), lue dans un sous-shell.
creds="${LAB_CREDS:-$HOME/.jazo/lab/app-credentials}"
if [[ -r "$creds" ]]; then
	(
		set -a
		# shellcheck disable=SC1090
		. "$creds"
		set +a
		scw object bucket list region=fr-par -o json 2>/dev/null |
			jq -r --arg p "$project_name-tfstate" '.[]? | select(.Name | startswith($p)) | "  attendu bucket d'\''état : \(.Name)"'
	) || true
else
	echo "  (bucket d'état non listé : $creds absent)"
fi
if [[ "$left" -ne 0 ]]; then
	echo "Des ressources restent dans « $project_name » : lancer make lab-destroy puis relancer cette vérification." >&2
	exit 1
fi
echo "Aucune ressource facturable dans « $project_name »."
