# Premières issues du dépôt public

Issues à ouvrir le jour de la publication (`scripts/github-setup.sh` les crée). Elles sont tirées des fichiers `*-reste-a-faire.md` et rédigées en anglais pour les contributeurs. Format lu par le script : un titre `## ` par issue, une ligne `Labels:`, puis le corps jusqu'au titre suivant.

## Show the console URL in the install summary and in `jazo status`
Labels: good first issue, cli

The install summary and `jazo status` list the API, Keycloak, Grafana and chat URLs, but not the console (`https://console.<domain>`). The local state file (`cluster.yaml`) has no `console` endpoint either.

Where to look: `internal/installer` (endpoints written at the end of the install) and `internal/cli/status.go`. Add the entry, update the tests in the same packages and the endpoint table in `docs/architecture.md`.

## `jazo preflight` should check that the registry port is free
Labels: good first issue, cli

On the `local` profile the installation needs ports 8080, 8443 and the registry port (5111 by default) free on `127.0.0.1`. `jazo preflight` does not check the registry port, so an occupied port is found only later, during the install.

Where to look: `internal/preflight`. Follow how the other ports are checked, and add a test with an occupied port.

## `jazo model delete` leaves the model in the `chat` tenant
Labels: good first issue, bug, cli

`jazo model delete <name>` removes the model from the `allowedModels` of the `default` tenant only. If the model was also allowed in the `chat` tenant, it stays listed there and the chat shows a model that no longer exists.

Where to look: `internal/cli/model.go`. Remove the model from every tenant that allows it, and add a test.

## Add `jazo tenant update`
Labels: help wanted, cli

There is no CLI command to change an existing tenant: display name, token quota, GPU quota, allowed models, OIDC group. Today you need `kubectl patch`, and the console says "the CLI has no equivalent command". One consequence is that a model deployed with `--shared` does not appear in the chat until it is added by hand to the `chat` tenant.

Proposal: `jazo tenant update <name> [--display-name] [--token-quota N] [--gpu-quota Q] [--add-model m] [--remove-model m] [--oidc-group g]`, with the same validation as `jazo tenant create`. The console's "equivalent command" box should then show it.

## Configurable currency in the cost dashboards
Labels: good first issue, dashboards

Costs are computed in the currency of `cost.currency`, but the Grafana dashboards cannot display it: Flux substitution is disabled on their ConfigMaps. Panels show a neutral unit and mention the currency only in their description.

Find a way to display the configured currency, for example a dashboard variable filled from a Prometheus label, and keep `test/policy/dashboards_test.go` green.

## Translate the installation guide to English
Labels: good first issue, documentation

`docs/client/guide-installation.md` is the guide shipped with every release, and it is in French. Add `docs/client/installation-guide.md` in English, keeping the commands identical. `test/policy/client_docs_test.go` checks that every `jazo` command quoted in the guide exists, so extend it to the English file.

## Translate the full README guide to English
Labels: good first issue, documentation

`README.fr.md` holds the full user guide (tenants, keys, models, audit, costs, upgrades). The English `README.md` is only a landing page. Translate the guide sections into `docs/en/guide.md` and link it from `README.md`.

## English messages for the CLI
Labels: help wanted, cli

All CLI messages are in French. Add an English message catalogue, chosen with `LANG` or a `--lang` flag, starting with `preflight`, `install` and `status`.

## Add a model to the catalogue
Labels: good first issue, models

The catalogue (`platform-core/models/catalog.yaml`) lists the models JAZO can deploy, with their source, checksums, runtime and licence. Propose a model you use, with an open licence: Apache-2.0, MIT, or a licence whose terms you state. Follow an existing entry, and run `go test ./test/policy/...`, which checks the catalogue.

## Rate limiting on `jazo-api`
Labels: help wanted, security

`jazo-api` has no rate limit per token, address or route. A valid token can saturate the API and the Loki and Prometheus queries behind it. Propose a design first: in the API, or in Envoy Gateway in front of it.

## Pin product images by digest
Labels: help wanted, security

The `jazo-api` and operator images are referenced by tag. Third-party images are pinned in `platform-core/VERSIONS.md`, some of them by digest. Reference the product images by digest, which the installer knows after building them.

## Trim or summarise long chat histories
Labels: help wanted, chat

Each model has a context window (`contextLength` in the catalogue, passed to vLLM as `--max-model-len`). A long chat conversation eventually exceeds it, and nothing trims or summarises the history. First reproduce it and describe what the user sees. Then propose a strategy: an Open WebUI setting, or the LiteLLM gateway.

## Support another French cloud provider
Labels: help wanted, cloud

The `cloud` profile is written for Scaleway: registry keys, DNS-01 webhook and load balancer zone. Make it work on another provider, such as OVHcloud Managed Kubernetes or Outscale, with a provider-neutral configuration. Start with a design issue.
