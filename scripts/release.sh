#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Construit une version de JAZO à remettre à un client (ADR 0014, décisions
# D51 à D53) : une archive par plateforme, SHA256SUMS et, sauf avec
# RELEASE_UNSIGNED=1, sa signature SSH. Ne publie rien : la remise des
# archives est une étape manuelle, hors de ce script.
#
#   <RELEASE_OUT>/<version>/jazo-<version>-<os>-<arch>.tar.gz
#   <RELEASE_OUT>/<version>/SHA256SUMS
#   <RELEASE_OUT>/<version>/SHA256SUMS.sig
#
# Chaque archive contient un dossier jazo-<version>/ : jazo, LISEZMOI.md,
# NOTES-DE-VERSION.md, VERSIONS.md, exemples/jazo.cloud.yaml,
# exemples/jazo.local.yaml, jazo-release.pub, openapi.yaml, LICENSE (AGPL-3.0)
# et NOTICE (composants tiers), ADR 0015.
#
# Refuse : un arbre de travail modifié, une version hors de vX.Y.Z ou
# vX.Y.Z-rc.N, une étiquette de ce nom posée sur un autre commit, une clé de
# signature absente ou étrangère au fichier de clé publique, un dossier de
# sortie déjà présent.
#
# Variables :
#   RELEASE_VERSION    version (défaut : l'étiquette exacte de HEAD)
#   RELEASE_KEY        clé privée de signature (défaut : ~/.jazo/release/signing-key)
#   RELEASE_PUBKEY     fichier allowed_signers joint aux archives ; il doit
#                      contenir la clé publique de RELEASE_KEY
#                      (défaut : docs/client/jazo-release.pub)
#   RELEASE_UNSIGNED   1 : version sans signature (tests, candidats)
#   RELEASE_PLATFORMS  parmi darwin-arm64 darwin-amd64 linux-amd64 linux-arm64
#                      (défaut : les quatre)
#   RELEASE_OUT        dossier de sortie (défaut : dist)
set -euo pipefail
umask 022

# Identity and namespace of the signature: the client passes the same ones
# to ssh-keygen -Y verify.
signer="release@jazo.ai"
namespace="jazo-release"
all_platforms="darwin-arm64 darwin-amd64 linux-amd64 linux-arm64"
version_pattern='^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$'

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

version="${RELEASE_VERSION:-}"
key="${RELEASE_KEY:-$HOME/.jazo/release/signing-key}"
pubkey="${RELEASE_PUBKEY:-docs/client/jazo-release.pub}"
unsigned="${RELEASE_UNSIGNED:-0}"
platforms="${RELEASE_PLATFORMS:-$all_platforms}"
out="${RELEASE_OUT:-dist}"

die() {
	echo "Erreur : $*" >&2
	exit 1
}

sha256() {
	if command -v shasum >/dev/null; then
		shasum -a 256 "$@"
	else
		sha256sum "$@"
	fi
}

# pack <archive> <directory> <entry>: no owner of this machine, no macOS
# metadata (._ files) in the archive.
pack() {
	if tar --version 2>/dev/null | grep -q bsdtar; then
		COPYFILE_DISABLE=1 tar -czf "$1" --uid 0 --gid 0 --uname root --gname root -C "$2" "$3"
	else
		tar -czf "$1" --owner=root:0 --group=root:0 -C "$2" "$3"
	fi
}

for c in git go make tar; do
	command -v "$c" >/dev/null || die "$c introuvable"
done

# --- Refusals, before anything is built ---------------------------------------
if [[ -z "$version" ]]; then
	version="$(git describe --tags --exact-match HEAD 2>/dev/null)" ||
		die "aucune version : donner RELEASE_VERSION ou poser une étiquette sur HEAD"
fi
[[ "$version" =~ $version_pattern ]] ||
	die "version « $version » refusée : vX.Y.Z ou vX.Y.Z-rc.N attendu (par exemple v0.3.0 ou v0.3.0-rc.1)"

head="$(git rev-parse HEAD)"
if tagged="$(git rev-parse -q --verify "refs/tags/$version^{commit}")" && [[ "$tagged" != "$head" ]]; then
	die "l'étiquette $version désigne le commit ${tagged:0:12}, pas HEAD (${head:0:12})"
fi

[[ -z "$(git status --porcelain)" ]] ||
	die "arbre de travail modifié : valider ou remiser les changements avant de construire une version"

[[ -n "${platforms// /}" ]] || die "RELEASE_PLATFORMS est vide"
for p in $platforms; do
	[[ " $all_platforms " == *" $p "* ]] || die "plateforme « $p » inconnue : $all_platforms"
done

case "$unsigned" in
0 | 1) ;;
*) die "RELEASE_UNSIGNED vaut 0 ou 1" ;;
esac

sources=(
	LICENSE
	NOTICE
	docs/client/guide-installation.md
	docs/client/notes-de-version.md
	platform-core/VERSIONS.md
	docs/client/exemples/jazo.cloud.yaml
	docs/client/exemples/jazo.local.yaml
	internal/api/openapi.yaml
	"$pubkey"
)
for f in "${sources[@]}"; do
	[[ -f "$f" ]] || die "fichier de l'archive absent : $f"
done

if [[ "$unsigned" == 0 ]]; then
	command -v ssh-keygen >/dev/null || die "ssh-keygen introuvable"
	[[ -f "$key" ]] ||
		die "clé de signature absente ($key) : make release-key, ou RELEASE_UNSIGNED=1 pour une version de test"
	public="$(ssh-keygen -y -f "$key")" || die "clé de signature illisible : $key"
	read -r _ blob _ <<<"$public"
	grep -qF -- "$blob" "$pubkey" ||
		die "$pubkey ne contient pas la clé publique de $key : le client ne pourrait pas vérifier la version"
fi

dest="$out/$version"
[[ ! -e "$dest" ]] || die "$dest existe déjà : le supprimer ou choisir une autre version"

# --- Build ---------------------------------------------------------------------
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/out"

echo "JAZO $version (commit ${head:0:12}) : $platforms"
# The operator and jazo-api binaries embedded in the CLI carry the version of
# the release, not the one of git describe.
make --no-print-directory build-operator build-api VERSION="$version"

for p in $platforms; do
	os="${p%-*}"
	arch="${p#*-}"
	stage="$work/$p/jazo-$version"
	mkdir -p "$stage/exemples"
	echo "jazo $p"
	CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$stage/jazo" ./cmd/jazo
	chmod 0755 "$stage/jazo"
	install -m 0644 docs/client/guide-installation.md "$stage/LISEZMOI.md"
	install -m 0644 docs/client/notes-de-version.md "$stage/NOTES-DE-VERSION.md"
	install -m 0644 platform-core/VERSIONS.md "$stage/VERSIONS.md"
	install -m 0644 docs/client/exemples/jazo.cloud.yaml docs/client/exemples/jazo.local.yaml "$stage/exemples/"
	install -m 0644 "$pubkey" "$stage/jazo-release.pub"
	install -m 0644 internal/api/openapi.yaml "$stage/openapi.yaml"
	install -m 0644 LICENSE NOTICE "$stage/"
	pack "$work/out/jazo-$version-$p.tar.gz" "$work/$p" "jazo-$version"
	rm -rf "${work:?}/$p"
done

# The tree must be what it was: a build that writes a tracked file would give
# a binary that does not match its commit.
[[ -z "$(git status --porcelain)" ]] || die "la construction a modifié l'arbre de travail : version abandonnée"

(cd "$work/out" && sha256 jazo-"$version"-*.tar.gz >SHA256SUMS)

if [[ "$unsigned" == 0 ]]; then
	ssh-keygen -q -Y sign -f "$key" -n "$namespace" "$work/out/SHA256SUMS"
	# What the client will run, against the public key shipped in the archives.
	ssh-keygen -Y verify -f "$pubkey" -I "$signer" -n "$namespace" \
		-s "$work/out/SHA256SUMS.sig" <"$work/out/SHA256SUMS" >/dev/null ||
		die "la signature produite ne se vérifie pas avec $pubkey"
fi

mkdir -p "$out"
mv "$work/out" "$dest"

echo
echo "Version $version écrite dans $dest :"
(cd "$dest" && du -h -- * | awk '{printf "  %-8s %s\n", $1, $2}')
echo
echo "Sommes SHA-256 :"
sed 's/^/  /' "$dest/SHA256SUMS"
echo
if [[ "$unsigned" == 0 ]]; then
	echo "Signée par la clé (empreinte à transmettre au client par un second canal) :"
	echo "  $(ssh-keygen -y -f "$key" | ssh-keygen -lf -)"
else
	echo "Version NON SIGNÉE (RELEASE_UNSIGNED=1) : réservée aux tests, à ne pas remettre à un client."
fi
