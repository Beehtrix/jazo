#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Contrôle la chaîne de livraison (make test-release, ADR 0014, D55) : joue
# scripts/release.sh avec une clé jetable, dans un dossier temporaire, puis
# vérifie les archives comme le ferait un client.
#
#   - refus : version hors motif, arbre modifié, clé absente, clé étrangère au
#     fichier de clé publique, plateforme inconnue, dossier de sortie présent ;
#   - version non signée (plateforme de la machine) : sommes, pas de signature ;
#   - version signée v0.0.0-rc.1 (plateforme de la machine et linux-amd64) :
#     contenu exact des archives, mode de jazo, propriétaire, sommes,
#     signature, `jazo version`, cible de chaque binaire, puis les deux
#     commandes du guide dans un dossier qui ne contient qu'une archive ;
#   - un octet modifié fait échouer la somme, une somme modifiée ou une autre
#     clé publique font échouer la signature.
#
# Part d'un arbre de travail propre (release.sh refuse les autres) et n'y
# laisse rien que git suive : rien dans dist/. Les binaires embarqués et
# l'export de la console, ignorés par git, sont reconstruits à la version
# d'essai ; `make build` les refait. Construit deux fois les binaires
# embarqués et trois fois jazo : compter plusieurs minutes. Hors CI.
set -euo pipefail

version="v0.0.0-rc.1"
signer="release@jazo.ai"
namespace="jazo-release"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() {
	echo "ÉCHEC : $*" >&2
	exit 1
}

ok() { echo "OK    $*"; }
# Entry names of a directory, hidden ones included, one per line, sorted.
names_in() { find "$1" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort; }

sha256() {
	if command -v shasum >/dev/null; then
		shasum -a 256 "$@"
	else
		sha256sum "$@"
	fi
}

for c in git go make tar ssh-keygen cmp; do
	command -v "$c" >/dev/null || fail "$c introuvable"
done
[[ -z "$(git status --porcelain)" ]] ||
	fail "arbre de travail modifié : make test-release part d'un arbre propre (valider ou remiser les changements d'abord)"

tmp="$(mktemp -d)"
marker="$root/release-check-$$.tmp"
trap 'rm -rf "$tmp" "$marker"' EXIT

host="$(go env GOOS)-$(go env GOARCH)"
platforms="$host"
[[ "$host" == linux-amd64 ]] || platforms="$host linux-amd64"

# --- Throwaway keys --------------------------------------------------------------
# The recipe of make release-key, on paths of the temporary directory: HOME
# moves too, so that a recipe ignoring its variables could not reach the real
# key.
key="$tmp/keys/signing-key"
pub="$tmp/keys/jazo-release.pub"
mkdir -p "$tmp/home" "$tmp/keys"
HOME="$tmp/home" make --no-print-directory release-key RELEASE_KEY="$key" RELEASE_PUBKEY="$pub" >"$tmp/key.log"
[[ -f "$key" && -s "$pub" ]] || fail "make release-key n'a pas écrit $key et $pub"
[[ -z "$(ls -A "$tmp/home")" ]] || fail "make release-key a écrit sous HOME malgré RELEASE_KEY"
[[ "$(find "$key" -perm 600 | wc -l)" -eq 1 ]] || fail "la clé privée n'est pas en mode 0600"
grep -q "^$signer namespaces=\"$namespace\" ssh-ed25519 " "$pub" || fail "format de $pub inattendu"
before="$(sha256 "$key" "$pub")"
HOME="$tmp/home" make --no-print-directory release-key RELEASE_KEY="$key" RELEASE_PUBKEY="$pub" >>"$tmp/key.log"
[[ "$(sha256 "$key" "$pub")" == "$before" ]] || fail "un second make release-key a changé la clé"
# A key that cannot be read costs the public file nothing.
printf 'pas une clé\n' >"$tmp/keys/broken"
cp "$pub" "$tmp/keys/kept.pub"
if HOME="$tmp/home" make --no-print-directory release-key RELEASE_KEY="$tmp/keys/broken" RELEASE_PUBKEY="$tmp/keys/kept.pub" >>"$tmp/key.log" 2>&1; then
	fail "make release-key a accepté une clé illisible"
fi
cmp -s "$pub" "$tmp/keys/kept.pub" || fail "make release-key a réécrit la clé publique sans avoir lu la clé"
ok "make release-key : clé ed25519 en 0600, clé publique au format allowed_signers, sans effet la seconde fois, clé publique intacte devant une clé illisible"

other="$tmp/keys/other-key"
other_pub="$tmp/keys/other-release.pub"
ssh-keygen -q -t ed25519 -N '' -C other -f "$other"
printf '%s namespaces="%s" %s\n' "$signer" "$namespace" "$(ssh-keygen -y -f "$other" | cut -d' ' -f1,2)" >"$other_pub"

export RELEASE_VERSION="$version" RELEASE_KEY="$key" RELEASE_PUBKEY="$pub" \
	RELEASE_UNSIGNED=0 RELEASE_PLATFORMS="$platforms" RELEASE_OUT="$tmp/out"

# --- Refusals --------------------------------------------------------------------
# expect_refusal <what> <fragment of the message> [VARIABLE=value...]
expect_refusal() {
	local what="$1" want="$2" log="$tmp/refusal.log"
	shift 2
	if env "$@" scripts/release.sh >"$log" 2>&1; then
		fail "$what : version construite au lieu d'être refusée"
	fi
	if ! grep -qF -- "$want" "$log"; then
		cat "$log" >&2
		fail "$what : refus sans le message attendu « $want »"
	fi
	ok "refus : $what"
}

expect_refusal "version v1" "vX.Y.Z ou vX.Y.Z-rc.N attendu" RELEASE_VERSION=v1
expect_refusal "version v1.2.3-dirty" "vX.Y.Z ou vX.Y.Z-rc.N attendu" RELEASE_VERSION=v1.2.3-dirty
expect_refusal "version 1.2.3 sans v" "vX.Y.Z ou vX.Y.Z-rc.N attendu" RELEASE_VERSION=1.2.3
: >"$marker"
expect_refusal "arbre de travail modifié" "arbre de travail modifié" RELEASE_UNSIGNED=1
rm -f "$marker"
[[ -z "$(git status --porcelain)" ]] || fail "le contrôle a laissé l'arbre de travail modifié"
expect_refusal "clé de signature absente" "clé de signature absente" RELEASE_KEY="$tmp/keys/absent"
expect_refusal "clé étrangère à la clé publique" "ne contient pas la clé publique" RELEASE_PUBKEY="$other_pub"
expect_refusal "plateforme inconnue" "inconnue" RELEASE_PLATFORMS=windows-amd64
[[ ! -e "$tmp/out" ]] || fail "un refus a écrit dans le dossier de sortie"

# --- Unsigned release --------------------------------------------------------------
env RELEASE_UNSIGNED=1 RELEASE_KEY="$tmp/keys/absent" RELEASE_PLATFORMS="$host" RELEASE_OUT="$tmp/unsigned" \
	scripts/release.sh >"$tmp/unsigned.log" 2>&1 || {
	cat "$tmp/unsigned.log" >&2
	fail "version non signée : construction en échec"
}
want="$(printf '%s\n' SHA256SUMS "jazo-$version-$host.tar.gz")"
[[ "$(names_in "$tmp/unsigned/$version")" == "$want" ]] ||
	fail "version non signée : contenu inattendu : $(names_in "$tmp/unsigned/$version" | tr '\n' ' ')"
(cd "$tmp/unsigned/$version" && sha256 -c SHA256SUMS >/dev/null) || fail "version non signée : sommes fausses"
grep -q "NON SIGNÉE" "$tmp/unsigned.log" || fail "version non signée : la sortie ne le dit pas"
ok "version non signée ($host) : une archive, ses sommes, aucune signature"

# --- Signed release ----------------------------------------------------------------
scripts/release.sh >"$tmp/signed.log" 2>&1 || {
	cat "$tmp/signed.log" >&2
	fail "version signée : construction en échec"
}
rel="$tmp/out/$version"
want="SHA256SUMS"$'\n'"SHA256SUMS.sig"
for p in $platforms; do
	want+=$'\n'"jazo-$version-$p.tar.gz"
done
[[ "$(names_in "$rel")" == "$(LC_ALL=C sort <<<"$want")" ]] ||
	fail "version signée : contenu inattendu : $(names_in "$rel" | tr '\n' ' ')"

# LC_ALL=C: sha256sum translates FAILED, which a check below reads.
verify_sums() { (cd "$1" && LC_ALL=C sha256 -c SHA256SUMS); }
verify_signature() { # <directory> <allowed_signers>
	ssh-keygen -Y verify -f "$2" -I "$signer" -n "$namespace" -s "$1/SHA256SUMS.sig" <"$1/SHA256SUMS"
}

verify_sums "$rel" >/dev/null || fail "sommes fausses"
verify_signature "$rel" "$pub" >/dev/null 2>&1 || fail "signature refusée par la clé publique de la version"
[[ "$(wc -l <"$rel/SHA256SUMS" | tr -d ' ')" -eq "$(wc -w <<<"$platforms" | tr -d ' ')" ]] ||
	fail "SHA256SUMS ne liste pas une somme par archive"
ok "version signée ($platforms) : sommes et signature vérifiées"

entries="$(printf "jazo-$version/%s\n" LICENSE LISEZMOI.md NOTES-DE-VERSION.md NOTICE VERSIONS.md \
	exemples/jazo.cloud.yaml exemples/jazo.local.yaml jazo jazo-release.pub openapi.yaml | LC_ALL=C sort)"
user="$(id -un)"
for p in $platforms; do
	archive="$rel/jazo-$version-$p.tar.gz"
	got="$(tar -tzf "$archive" | grep -v '/$' | LC_ALL=C sort)"
	[[ "$got" == "$entries" ]] || fail "$p : contenu de l'archive inattendu :"$'\n'"$got"
	listing="$(tar -tvzf "$archive")"
	grep -q "^-rwxr-xr-x .*jazo-$version/jazo\$" <<<"$listing" || fail "$p : jazo n'est pas en mode 0755"
	if grep -Eqv ' root[ /]' <<<"$listing"; then
		fail "$p : une entrée de l'archive n'appartient pas à root"
	fi
	# Paths are left out: an account named jazo is in every one of them.
	# The edit is per line of a multi-line listing, which ${var//} cannot do.
	# shellcheck disable=SC2001
	if [[ "$user" != root ]] && sed "s| jazo-$version.*||" <<<"$listing" | grep -qw -- "$user"; then
		fail "$p : l'archive nomme l'utilisateur de cette machine ($user)"
	fi
	mkdir -p "$tmp/x/$p"
	tar -xzf "$archive" -C "$tmp/x/$p"
	dir="$tmp/x/$p/jazo-$version"
	[[ -z "$(find "$tmp/x/$p" -name '._*')" ]] || fail "$p : métadonnées macOS (._*) dans l'archive"
	cmp -s "$dir/jazo-release.pub" "$pub" || fail "$p : jazo-release.pub n'est pas la clé publique de la version"
	cmp -s "$dir/VERSIONS.md" platform-core/VERSIONS.md || fail "$p : VERSIONS.md diffère de platform-core/VERSIONS.md"
	cmp -s "$dir/LISEZMOI.md" docs/client/guide-installation.md || fail "$p : LISEZMOI.md diffère du guide"
	cmp -s "$dir/openapi.yaml" internal/api/openapi.yaml || fail "$p : openapi.yaml diffère du contrat de jazo-api"
	cmp -s "$dir/LICENSE" LICENSE || fail "$p : LICENSE diffère de celui du dépôt"
	cmp -s "$dir/NOTICE" NOTICE || fail "$p : NOTICE diffère de celui du dépôt"
	info="$(go version -m "$dir/jazo")"
	for want in "GOOS=${p%-*}" "GOARCH=${p#*-}" "CGO_ENABLED=0" "vcs.modified=false"; do
		grep -q "[[:space:]]$want\$" <<<"$info" || fail "$p : binaire sans « $want »"
	done
	# The public key inside the archive verifies the release it came in.
	verify_signature "$rel" "$dir/jazo-release.pub" >/dev/null 2>&1 || fail "$p : la clé publique de l'archive refuse la signature"
done
got="$("$tmp/x/$host/jazo-$version/jazo" version)"
[[ "$got" == "jazo $version" ]] || fail "jazo version rend « $got », « jazo $version » attendu"
ok "archives : huit fichiers attendus, jazo en 0755, binaires statiques de la bonne cible, jazo version = $version"

expect_refusal "dossier de sortie déjà présent" "existe déjà"

# --- What a client receives: one archive, the sums, the signature -------------------
# The two commands of the installation guide, as written there. SHA256SUMS
# lists every archive: without --ignore-missing the absent ones would fail.
client="$tmp/client"
mkdir "$client"
cp "$rel/jazo-$version-$host.tar.gz" "$rel/SHA256SUMS" "$rel/SHA256SUMS.sig" "$client/"
cp "$tmp/x/$host/jazo-$version/jazo-release.pub" "$client/"
(
	cd "$client" &&
		ssh-keygen -Y verify -f jazo-release.pub -I release@jazo.ai -n jazo-release -s SHA256SUMS.sig <SHA256SUMS >/dev/null 2>&1 &&
		sha256 --ignore-missing -c SHA256SUMS >/dev/null
) || fail "les deux commandes du guide échouent chez un client qui n'a reçu qu'une archive"
ok "commandes du guide : signature et somme vérifiées avec une seule archive (--ignore-missing)"

# --- Altered or foreign releases -----------------------------------------------------
bad="$tmp/altered"
mkdir "$bad"
cp "$rel"/* "$bad/"
target="$bad/jazo-$version-$host.tar.gz"
offset=$(($(wc -c <"$target") / 2))
byte="$(dd if="$target" bs=1 skip="$offset" count=1 2>/dev/null | od -An -tu1 | tr -d ' ')"
printf '%b' "$(printf '\\0%03o' $(((byte + 1) % 256)))" | dd of="$target" bs=1 seek="$offset" conv=notrunc 2>/dev/null
if verify_sums "$bad" >"$tmp/sums.log" 2>&1; then
	fail "un octet modifié dans une archive n'a pas fait échouer la somme"
fi
grep -q "jazo-$version-$host.tar.gz: FAILED" "$tmp/sums.log" || fail "la somme en échec ne nomme pas l'archive modifiée"
cp "$target" "$client/"
if (cd "$client" && sha256 --ignore-missing -c SHA256SUMS >/dev/null 2>&1); then
	fail "--ignore-missing a laissé passer une archive altérée"
fi
ok "archive altérée : shasum -c échoue et nomme l'archive, avec ou sans --ignore-missing"

# The attacker's next move: sums rewritten to match the altered archive.
(cd "$bad" && sha256 jazo-"$version"-*.tar.gz >SHA256SUMS)
verify_sums "$bad" >/dev/null || fail "les sommes réécrites ne correspondent pas aux archives"
if verify_signature "$bad" "$pub" >/dev/null 2>&1; then
	fail "des sommes réécrites n'ont pas fait échouer la signature"
fi
ok "sommes réécrites : ssh-keygen -Y verify échoue"

if verify_signature "$rel" "$other_pub" >/dev/null 2>&1; then
	fail "une autre clé publique a accepté la signature"
fi
ok "autre clé publique : ssh-keygen -Y verify échoue"

[[ ! -e "dist/$version" ]] || fail "le contrôle a écrit dans dist/"
[[ -z "$(git status --porcelain)" ]] || fail "le contrôle a laissé l'arbre de travail modifié"
echo
echo "Chaîne de livraison vérifiée en ${SECONDS} s."
