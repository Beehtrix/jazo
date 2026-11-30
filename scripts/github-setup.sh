#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
# Configure le dépôt public de JAZO après sa création (ADR 0015) :
# description, sujets, Discussions, signalement privé des vulnérabilités,
# étiquettes, puis les issues de docs/open-source/first-issues.md.
# Usage : scripts/github-setup.sh <org/depot> [--issues]
# Agit sur GitHub avec le compte de `gh` : à lancer par Ayo, une seule fois.
set -euo pipefail
cd "$(dirname "$0")/.."

repo=${1:?usage: scripts/github-setup.sh <org/depot> [--issues]}
issues=${2:-}

gh repo edit "$repo" \
	--description "Sovereign AI platform on Kubernetes: one binary turns your GPUs into a governed ChatGPT-like service and OpenAI-compatible API." \
	--enable-discussions --enable-issues --enable-wiki=false \
	--add-topic kubernetes --add-topic llm --add-topic self-hosted --add-topic sovereign-ai \
	--add-topic vllm --add-topic llama-cpp --add-topic openai-api --add-topic gpu \
	--add-topic mlops --add-topic on-premise --add-topic gitops --add-topic ai-platform
gh api -X PUT "repos/$repo/private-vulnerability-reporting" >/dev/null

while IFS='|' read -r name color desc; do
	gh label create "$name" --repo "$repo" --color "$color" --description "$desc" --force
done <<'EOF'
good first issue|7057ff|Small and self-contained, good for newcomers
help wanted|008672|Larger change where contributions are welcome
triage|fbca04|Not yet reviewed by a maintainer
cli|1d76db|The jazo CLI
chat|1d76db|Open WebUI and the chat tenant
dashboards|1d76db|Grafana dashboards and the cost model
models|1d76db|The model catalogue and runtimes
cloud|1d76db|The cloud profile and providers
security|b60205|Security hardening
EOF

if [ "$issues" != "--issues" ]; then
	echo "github-setup : dépôt configuré ; relancer avec --issues pour créer les premières issues"
	exit 0
fi

# Découpe first-issues.md : « ## titre », « Labels: a, b », puis le corps.
title="" labels="" body=""
flush() {
	[ -n "$title" ] || return 0
	gh issue create --repo "$repo" --title "$title" --label "$labels" --body "$body"
}
while IFS= read -r line; do
	case "$line" in
	"## "*) flush; title=${line#"## "} labels="" body="" ;;
	"Labels: "*) labels=${line#"Labels: "} labels=${labels//, /,} ;;
	*) [ -n "$title" ] && body+="$line"$'\n' ;;
	esac
done <docs/open-source/first-issues.md
flush
