#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Liste les modules Go compilés dans les binaires de JAZO avec leur licence,
# devinée à partir du fichier de licence du module dans le cache Go
# (ADR 0015, docs/open-source/third-party-licenses.md). Sortie : lignes
# « | `module` | version | licence | ». Code de sortie 1 si une licence est
# inconnue ou de la famille GPL : il faut alors vérifier à la main.
set -euo pipefail
cd "$(dirname "$0")/.."

status=0
while read -r path version dir; do
	licence=""
	for f in "$dir"/*; do
		case "$(basename "$f" | tr '[:upper:]' '[:lower:]')" in
		license | license.* | licence | licence.* | copying | copying.txt) ;;
		*) continue ;;
		esac
		text=$(head -c 3000 "$f")
		case "$text" in
		*"Apache License"*) one=Apache-2.0 ;;
		*"Mozilla Public License"*) one=MPL-2.0 ;;
		*"Attribution-ShareAlike 4.0"*) one=CC-BY-SA-4.0 ;; # documentation only (go-digest)
		*"Permission is hereby granted, free of charge"*) one=MIT ;;
		*"ISC License"* | *"Permission to use, copy, modify, and/or distribute"*) one=ISC ;;
		*"Redistribution and use in source and binary forms"*)
			if grep -q "Neither the name" <<<"$text"; then one=BSD-3-Clause; else one=BSD-2-Clause; fi ;;
		*"GNU"*) one=GPL-family ;;
		*) one=UNKNOWN ;;
		esac
		licence=${licence:+$licence AND }$one
	done
	licence=${licence:-NOFILE}
	case "$licence" in *NOFILE* | *UNKNOWN* | *GPL-family*) status=1 ;; esac
	# shellcheck disable=SC2016 # backticks are Markdown, not a command
	printf '| `%s` | %s | %s |\n' "$path" "$version" "$licence"
done < <(go list -deps -f '{{if .Module}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' ./cmd/... |
	sort -u | grep -v '^jazo.ai/platform ')
exit "$status"
