#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Installs the pinned Node.js of the console build (ADR 0012, D34) into
# .tools/node of the repository, from nodejs.org, after checking the SHA-256
# written below. Nothing is installed on the system: the console-* targets of
# the Makefile put .tools/node/bin first in PATH.
#
# Idempotent: an installed .tools/node of the right version is kept. Fails
# closed on an unknown platform, a download error or a checksum mismatch.
set -euo pipefail

version="24.22.3"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tools="$root/.tools"
dest="$tools/node"

pinned="$(tr -d '[:space:]' < "$root/console/.node-version")"
if [[ "$pinned" != "$version" ]]; then
	echo "console/.node-version ($pinned) diffère de la version de scripts/node-toolchain.sh ($version)" >&2
	exit 1
fi

case "$(uname -s)-$(uname -m)" in
	Darwin-arm64) platform="darwin-arm64"; sum="1d64136c8a43d648d1b3bad10797a4c995b1ca032d2bde8799de43b37f058fe5" ;;
	Linux-x86_64) platform="linux-x64"; sum="4f2b175a6d53a5c617a80dba2676238a0688cef28c6da4eba35c7d844e66fcfb" ;;
	Linux-aarch64 | Linux-arm64) platform="linux-arm64"; sum="6e51a2ada00f0011cc266f65d98922b403d7ad88f809ca2aa615a5fe1ce6e86c" ;;
	*)
		echo "Plate-forme non prise en charge pour Node.js $version : $(uname -s)-$(uname -m)" >&2
		exit 1
		;;
esac

if [[ -x "$dest/bin/node" ]] && [[ "$("$dest/bin/node" --version 2>/dev/null)" == "v$version" ]]; then
	exit 0
fi

sha256() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

name="node-v$version-$platform"
mkdir -p "$tools"
work="$(mktemp -d "$tools/node-download.XXXXXX")"
trap 'rm -rf "$work"' EXIT

echo "Téléchargement de Node.js $version ($platform) depuis nodejs.org"
curl -fsSL --proto '=https' --tlsv1.2 -o "$work/$name.tar.xz" "https://nodejs.org/dist/v$version/$name.tar.xz"
got="$(sha256 "$work/$name.tar.xz")"
if [[ "$got" != "$sum" ]]; then
	echo "Somme SHA-256 de $name.tar.xz inattendue : $got (attendue : $sum)" >&2
	exit 1
fi
tar -xJf "$work/$name.tar.xz" -C "$work"
rm -rf "$dest"
mv "$work/$name" "$dest"
echo "Node.js $("$dest/bin/node" --version) installé dans .tools/node"
