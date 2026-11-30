VERSION := $(shell git describe --tags --always --dirty)
# Whole-suite timeout of `make e2e` (the journey of the console, J3c, takes
# up to 10 min more); CI sets its own on slow runners.
E2E_TIMEOUT ?= 70m
# Kubernetes API server and etcd binaries used by the operator envtest suite.
ENVTEST_K8S_VERSION ?= 1.37.0
ENVTEST_DIR ?= bin/envtest

# Directory of the operator binaries embedded in the CLI (internal/opimage).
OPERATOR_BIN_DIR := internal/opimage/bin
# Directory of the jazo-api binaries embedded in the CLI (internal/apiimage).
API_BIN_DIR := internal/apiimage/bin
# Static export of the console embedded in jazo-api (internal/api/ui).
UI_DIST_DIR := internal/api/ui/dist
# Every console-* target runs the repository-local Node.js (.tools/node, ADR
# 0012) first in PATH, never the system one, and without Next.js telemetry.
CONSOLE_ENV := PATH="$(CURDIR)/.tools/node/bin:$$PATH" NEXT_TELEMETRY_DISABLED=1

.PHONY: build build-operator build-api console-toolchain console-install console-build console-check console-dev console-browsers test-console test test-operator envtest-assets test-integration test-demo lint kustomize-check e2e generate manifests verify-generated

build: build-operator build-api
	go build -ldflags "-s -w -X main.version=$(VERSION)" -o bin/jazo ./cmd/jazo

# Cross-compiles the operator for the cluster architectures; `jazo install`
# builds its image from these binaries (embedded in bin/jazo).
build-operator:
	@for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X main.version=$(VERSION)" \
			-o $(OPERATOR_BIN_DIR)/jazo-operator-linux-$$arch ./cmd/jazo-operator || exit 1; \
	done

# Cross-compiles jazo-api like the operator, with the console embedded;
# `jazo install` builds its image from these binaries (embedded in bin/jazo).
build-api: console-build
	@for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X main.version=$(VERSION)" \
			-o $(API_BIN_DIR)/jazo-api-linux-$$arch ./cmd/jazo-api || exit 1; \
	done

# --- Console (console/, ADR 0012) --------------------------------------------
# Node.js 24.22.3 from nodejs.org into .tools/node (SHA-256 checked). The
# binary is the file target: one script run even under make -j, rerun when
# the script or .node-version change (the script is idempotent; touch gives
# the extracted binary, dated by the archive, a fresh time).
NODE_BIN := .tools/node/bin/node

console-toolchain: $(NODE_BIN)

$(NODE_BIN): scripts/node-toolchain.sh console/.node-version
	@scripts/node-toolchain.sh
	@touch $@

# npm ci only when the lock or the toolchain changed since the last install
# (npm writes node_modules/.package-lock.json), never an install script.
console-install: console/node_modules/.package-lock.json

console/node_modules/.package-lock.json: $(NODE_BIN) console/package.json console/package-lock.json
	cd console && $(CONSOLE_ENV) npm ci --ignore-scripts --no-audit --no-fund

# Static export (console/out), then copied into the embed directory of
# jazo-api, .gitkeep kept.
console-build: console-install
	cd console && $(CONSOLE_ENV) npm run build
	find $(UI_DIST_DIR) -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
	cp -R console/out/. $(UI_DIST_DIR)/

# ESLint, TypeScript, Vitest, then the build (what the CI job test runs).
console-check: console-install
	cd console && $(CONSOLE_ENV) npm run lint
	cd console && $(CONSOLE_ENV) npm run typecheck
	cd console && $(CONSOLE_ENV) npm test
	@$(MAKE) --no-print-directory console-build

# Development server on fakes (cmd/jazo-api-dev, D42, never shipped): the real
# handler of jazo-api over the fakes of internal/api/apitest and a fake OIDC
# issuer, on 127.0.0.1 only. Built into bin/, never into internal/apiimage;
# rebuilt on every call, as it embeds the console just built.
DEV_BIN := bin/jazo-api-dev

$(DEV_BIN): console-build
	go build -o $(DEV_BIN) ./cmd/jazo-api-dev

console-dev: $(DEV_BIN)
	./$(DEV_BIN) --bind-address=127.0.0.1:8787 --issuer-address=127.0.0.1:8788

# Chromium (headless shell only) of the locked @playwright/test into
# .tools/ms-playwright (git ignored), from Playwright's CDN, once per lock
# change; local only (D41).
PLAYWRIGHT_ENV := $(CONSOLE_ENV) PLAYWRIGHT_BROWSERS_PATH="$(CURDIR)/.tools/ms-playwright"
PLAYWRIGHT_STAMP := .tools/ms-playwright/.installed

console-browsers: $(PLAYWRIGHT_STAMP)

$(PLAYWRIGHT_STAMP): console/node_modules/.package-lock.json
	cd console && $(PLAYWRIGHT_ENV) npx --no-install playwright install --only-shell chromium
	@touch $@

# Browser tests (console/e2e) against jazo-api-dev, which Playwright starts and
# stops itself (webServer); not in the CI (D41).
test-console: $(DEV_BIN) $(PLAYWRIGHT_STAMP)
	cd console && $(PLAYWRIGHT_ENV) npx --no-install playwright test

test:
	go test ./...

# Prints the directory of the envtest binaries, downloading them on first use.
envtest-assets:
	@go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.25 use $(ENVTEST_K8S_VERSION) --bin-dir $(abspath $(ENVTEST_DIR)) -p path

test-operator:
	assets="$$($(MAKE) -s --no-print-directory envtest-assets)" && \
		{ [ -n "$$assets" ] || { echo "setup-envtest printed no asset path" >&2; exit 1; }; } && \
		KUBEBUILDER_ASSETS="$$assets" go test ./internal/operator/...

test-integration:
	go test -tags integration ./...

# Demo traffic generator (demo/traffic.py), without network: Python 3 and
# httpx are required (pip install httpx), which the CI does not install, hence
# a target separate from `make test`.
test-demo:
	python3 -m unittest discover -s demo -p 'test_*.py'

lint:
	golangci-lint run
	golangci-lint run --build-tags e2e

# Renders every cluster profile (platform-core/clusters/<profile>) and every
# spec.path of its Flux Kustomizations (two-space indent, unlike the JSON
# patch paths; a file may declare several). Flux allows files outside a
# Kustomization directory (the catalogue ConfigMap of product/operator, the
# shared redirect of infrastructure/configs/cloud-base): so does this check.
# A path naming ${JAZO_TLS_MODE} (cloud infra-configs, substituted by jazo-root)
# is rendered for every TLS mode.
JAZO_TLS_MODES := http01 dns01
kustomize-check:
	@test -d platform-core/clusters/local && test -d platform-core/clusters/cloud || { echo "kustomize-check: profiles local and cloud expected"; exit 1; }
	@for c in platform-core/clusters/*; do \
		n=0; \
		echo "kustomize $$c"; \
		kubectl kustomize "$$c" >/dev/null || exit 1; \
		for p in $$(for q in $$(sed -n 's/^  path:[[:space:]]*//p' $$c/*.yaml | tr -d "\"'" | sed 's#^\./##'); do \
				for m in $(JAZO_TLS_MODES); do echo "$$q" | sed "s/[$$]{JAZO_TLS_MODE}/$$m/"; done; \
			done | sort -u); do \
			echo "kustomize platform-core/$$p"; \
			kubectl kustomize --load-restrictor LoadRestrictionsNone "platform-core/$$p" >/dev/null || exit 1; \
			n=$$((n+1)); \
		done; \
		test $$n -gt 0 || { echo "kustomize-check: no Kustomization path found in $$c"; exit 1; }; \
	done

# Deep copies of the CRD types, and the types of the API for the console
# (console/src/api/schema.d.ts) from its contract internal/api/openapi.yaml, by
# the locked openapi-typescript.
generate: console-install
	go tool controller-gen object paths=./api/...
	cd console && $(CONSOLE_ENV) npx --no-install openapi-typescript ../internal/api/openapi.yaml -o src/api/schema.d.ts

manifests:
	go tool controller-gen crd:crdVersions=v1 paths=./api/... output:crd:artifacts:config=platform-core/product/crds

GENERATED := api platform-core/product/crds console/src/api/schema.d.ts

verify-generated: generate manifests
	git diff --exit-code -- $(GENERATED)
	@test -z "$$(git ls-files --others --exclude-standard -- $(GENERATED))" || { echo "untracked generated files"; exit 1; }

# The step c10_console_browser runs the journey of console/e2e-cluster in the
# Chromium of console-browsers (playwright.cluster.config.ts), never
# downloaded during the run.
e2e: build console-browsers
	go test -v -tags e2e -timeout $(E2E_TIMEOUT) ./test/e2e/...

# --- Delivery (ADR 0014, docs/client/) ---------------------------------------
# One archive per platform, SHA256SUMS and its SSH signature under
# dist/<version>/ (scripts/release.sh reads RELEASE_VERSION, RELEASE_UNSIGNED,
# RELEASE_PLATFORMS, RELEASE_OUT and the two variables below). Nothing here
# publishes: handing the archives to a client is a manual step. Never in CI.
# The private signing key stays out of the repository; its public half is
# committed in the allowed_signers format and shipped in every archive.
RELEASE_KEY ?= $(HOME)/.jazo/release/signing-key
RELEASE_PUBKEY ?= docs/client/jazo-release.pub
export RELEASE_KEY RELEASE_PUBKEY

.PHONY: release release-key test-release

release:
	@scripts/release.sh

# Generates the signing key once (ed25519, no passphrase, 0600) and writes its
# public half; an existing key is kept, only the public file is rewritten,
# and only once the key has been read.
# The fingerprint printed last is what the client receives by a second channel.
release-key:
	@mkdir -p "$(dir $(RELEASE_KEY))" && chmod 700 "$(dir $(RELEASE_KEY))"
	@test -f "$(RELEASE_KEY)" || { ssh-keygen -q -t ed25519 -N '' -C jazo-release -f "$(RELEASE_KEY)" && echo "Clé de signature créée : $(RELEASE_KEY)"; }
	@chmod 600 "$(RELEASE_KEY)"
	@pub="$$(ssh-keygen -y -f "$(RELEASE_KEY)" </dev/null | cut -d' ' -f1,2)"; \
		[ -n "$$pub" ] || { echo "clé de signature illisible : $(RELEASE_KEY) ; $(RELEASE_PUBKEY) reste tel quel" >&2; exit 1; }; \
		printf 'release@jazo.ai namespaces="jazo-release" %s\n' "$$pub" > "$(RELEASE_PUBKEY)"
	@echo "Clé publique écrite dans $(RELEASE_PUBKEY) ; empreinte à transmettre au client par un second canal :"
	@ssh-keygen -y -f "$(RELEASE_KEY)" | ssh-keygen -lf -

# Builds an unsigned then a signed release with a throwaway key in a temporary
# directory and checks them as a client would; needs a clean working tree.
test-release:
	@scripts/release-check.sh

# --- Lab Scaleway (lab/, OpenTofu) -------------------------------------------
# Secrets never touch the repository nor the terminal: the personal key comes
# from the scw profile, the application key from $(LAB_HOME)/app-credentials,
# the state passphrase from $(LAB_HOME)/state-passphrase (generated once).
# Only the DNS-01 key (dns-credentials) and the registry pull key
# (pull-credentials) enter the cluster; app-credentials stays on this machine.
LAB_HOME       := $(HOME)/.jazo/lab
LAB_PASSPHRASE := $(LAB_HOME)/state-passphrase
LAB_CREDS      := $(LAB_HOME)/app-credentials
LAB_PULL_CREDS := $(LAB_HOME)/pull-credentials
LAB_DNS_CREDS  := $(LAB_HOME)/dns-credentials
LAB_BOOT_STATE := $(LAB_HOME)/bootstrap.tfstate
# Local state of the lab cluster (jazo install); moved aside by lab-destroy.
LAB_CLUSTER_DIR = $(or $(JAZO_HOME),$(HOME)/.jazo)/clusters/jazo-lab
LAB_TOFU       ?= tofu
# Size of the GPU pool applied by lab-apply (lab-gpu-on sets 1).
LAB_GPU        ?= 0

.PHONY: lab-validate lab-passphrase lab-bootstrap lab-plan lab-apply lab-install lab-e2e lab-gpu-on lab-gpu-off lab-upgrade lab-destroy lab-destroy-all lab-verify-empty lab-rotate-key

# fmt -check + init -backend=false + validate on both roots, no credentials.
# A separate data directory keeps the real working directory (backend, state)
# out of the way.
lab-validate:
	@for r in bootstrap main; do \
		echo "tofu lab/$$r"; \
		$(LAB_TOFU) -chdir=lab/$$r fmt -check -recursive -diff || exit 1; \
		TF_DATA_DIR=.terraform-validate $(LAB_TOFU) -chdir=lab/$$r init -backend=false -input=false >/dev/null || exit 1; \
		TF_DATA_DIR=.terraform-validate $(LAB_TOFU) -chdir=lab/$$r validate -no-color || exit 1; \
	done

lab-passphrase:
	@mkdir -p $(LAB_HOME) && chmod 700 $(LAB_HOME)
	@test -s $(LAB_PASSPHRASE) || { umask 077; openssl rand -hex 32 > $(LAB_PASSPHRASE); echo "Phrase de passe d'état générée dans $(LAB_PASSPHRASE)"; }
	@chmod 600 $(LAB_PASSPHRASE)

# Shell prologue: passphrase + personal key (scw profile), bootstrap init on
# the local state of $(LAB_HOME).
LAB_ENV_PERSONAL = set -e; \
	export TF_VAR_state_passphrase="$$(cat $(LAB_PASSPHRASE))"; \
	export SCW_ACCESS_KEY="$$(scw config get access-key)" SCW_SECRET_KEY="$$(scw config get secret-key)" \
		SCW_DEFAULT_ORGANIZATION_ID="$$(scw config get default-organization-id)" SCW_DEFAULT_PROJECT_ID="$$(scw config get default-project-id)"; \
	test -n "$$SCW_ACCESS_KEY" -a -n "$$SCW_SECRET_KEY" || { echo "Clé personnelle absente du profil scw (scw init)" >&2; exit 1; }; \
	$(LAB_TOFU) -chdir=lab/bootstrap init -input=false -reconfigure -backend-config=path=$(LAB_BOOT_STATE) >/dev/null

# Shell prologue: passphrase + application key, then lab/main init on the
# bootstrap bucket.
LAB_ENV_MAIN = set -e; \
	export TF_VAR_state_passphrase="$$(cat $(LAB_PASSPHRASE))"; \
	test -s $(LAB_CREDS) || { echo "$(LAB_CREDS) absent : lancer make lab-bootstrap" >&2; exit 1; }; \
	unset SCW_DEFAULT_ORGANIZATION_ID SCW_PROFILE; \
	set -a; . $(LAB_CREDS); set +a; \
	export AWS_ACCESS_KEY_ID="$$SCW_ACCESS_KEY" AWS_SECRET_ACCESS_KEY="$$SCW_SECRET_KEY"; \
	$(LAB_TOFU) -chdir=lab/bootstrap init -input=false -reconfigure -backend-config=path=$(LAB_BOOT_STATE) >/dev/null; \
	bucket="$$($(LAB_TOFU) -chdir=lab/bootstrap output -raw state_bucket)"; \
	export TF_VAR_dns_project_id="$$($(LAB_TOFU) -chdir=lab/bootstrap output -raw dns_project_id)"; \
	$(LAB_TOFU) -chdir=lab/main init -input=false -reconfigure -backend-config=bucket="$$bucket" >/dev/null

# Project jazo-lab, IAM applications + keys (jazo-lab, jazo-lab-dns,
# jazo-lab-pull), state bucket (personal key, once).
lab-bootstrap: lab-passphrase
	@$(LAB_ENV_PERSONAL); $(LAB_TOFU) -chdir=lab/bootstrap apply -input=false -auto-approve
	@chmod 600 $(LAB_BOOT_STATE); test ! -f $(LAB_BOOT_STATE).backup || chmod 600 $(LAB_BOOT_STATE).backup

# Read-only plan of lab/main.
lab-plan:
	@$(LAB_ENV_MAIN); $(LAB_TOFU) -chdir=lab/main plan -input=false -var gpu_pool_size=$(LAB_GPU)

# Cluster, pools, registry, IP and DNS (application key), GPU pool at LAB_GPU.
lab-apply:
	@$(LAB_ENV_MAIN); $(LAB_TOFU) -chdir=lab/main apply -input=false -auto-approve -var gpu_pool_size=$(LAB_GPU)

# jazo install on the lab (after lab-apply and build): the push password
# (application secret key) is exported from $(LAB_CREDS), never echoed; the
# cluster receives the pull and DNS keys only (files named by jazo.yaml).
lab-install:
	@for f in $(LAB_CREDS) $(LAB_PULL_CREDS) $(LAB_DNS_CREDS); do \
		test -s $$f || { echo "$$f absent : lancer make lab-bootstrap" >&2; exit 1; }; \
	done
	@test -s lab/out/jazo.yaml || { echo "lab/out/jazo.yaml absent : lancer make lab-apply" >&2; exit 1; }
	@set -a; . $(LAB_CREDS); set +a; ./bin/jazo install --config lab/out/jazo.yaml

# Full lab run, timed (apply, preflight, install, public checks, traffic,
# upgrade, report lab/out/report.json), then destroy + verify-empty
# (LAB_E2E_KEEP=1 keeps the lab up).
lab-e2e:
	@scripts/lab-e2e.sh

# jazo upgrade of the lab (after build): same credentials as lab-install.
lab-upgrade:
	@test -s $(LAB_CREDS) || { echo "$(LAB_CREDS) absent : lancer make lab-bootstrap" >&2; exit 1; }
	@set -a; . $(LAB_CREDS); set +a; ./bin/jazo upgrade --cluster jazo-lab

lab-gpu-on:
	@$(MAKE) --no-print-directory lab-apply LAB_GPU=1

lab-gpu-off:
	@$(MAKE) --no-print-directory lab-apply LAB_GPU=0

# Destroys lab/main only: the bootstrap (project, keys, bucket) costs ~0 and
# stays. The local state of the destroyed cluster is then moved aside, so that
# the next lab-install starts from a clean state.
lab-destroy:
	@$(LAB_ENV_MAIN); $(LAB_TOFU) -chdir=lab/main destroy -input=false -auto-approve
	@if [ -d "$(LAB_CLUSTER_DIR)" ]; then \
		d="$(LAB_CLUSTER_DIR).destroyed-$$(date +%Y%m%d-%H%M%S)"; \
		mv "$(LAB_CLUSTER_DIR)" "$$d" && echo "État local du cluster déplacé dans $$d"; \
	fi

# Destroys lab/main then lab/bootstrap (key, bucket, project), with confirmation.
# The bucket is applied first so that force_destroy (versioned bucket, never
# empty) is in the state when destroy reads it.
lab-destroy-all: lab-destroy
	@$(LAB_ENV_PERSONAL); $(LAB_TOFU) -chdir=lab/bootstrap apply -input=false -auto-approve -target=scaleway_object_bucket.state; \
		$(LAB_TOFU) -chdir=lab/bootstrap destroy -input=true

lab-verify-empty:
	@scripts/lab-verify-empty.sh

# New keys for the three applications (the previous ones are revoked) and new
# credential files; make lab-install (or lab-upgrade) then refreshes the
# Secrets of a running cluster.
lab-rotate-key:
	@$(LAB_ENV_PERSONAL); $(LAB_TOFU) -chdir=lab/bootstrap apply -input=false -auto-approve \
		-replace=scaleway_iam_api_key.lab -replace=scaleway_iam_api_key.dns -replace=scaleway_iam_api_key.pull
