# Contributing to JAZO

Thank you for helping. This page explains how to propose a change and how it gets reviewed.

## Before you start

- **Small fixes** (typos, docs, an obvious bug): open a pull request directly.
- **Anything larger** (a new feature, a new component, a change of behaviour): open an issue or a discussion first. Structuring choices are recorded as ADRs in `docs/adr/`, and we would rather agree on the approach before you spend time on code.
- **Security issues**: never in a public issue. See [SECURITY.md](SECURITY.md).

The maintainers work on JAZO part-time. Expect a first answer within **5 working days**. If nothing has happened after that, a polite ping is welcome.

## Contributor licence agreement

Before your first pull request is merged, you sign the [JAZO Contributor Licence Agreement](CLA.md). A bot asks for it on the pull request, and signing takes one comment. You keep the copyright on your contribution. The CLA lets JAZO distribute it under the AGPL-3.0 and under commercial licences, which fund the project's maintenance.

## Development setup

You need Go ≥ 1.27, Docker (at least 10 GB of memory for the end-to-end test), [k3d](https://k3d.io) ≥ 5.6 and `shellcheck`. Node.js for the console is downloaded into `.tools/` by the Makefile.

```bash
make build            # CLI with the embedded operator and API
make lint             # golangci-lint
make test             # unit tests
go test ./test/policy/...   # repository policies (pinned versions, licences, boundaries)
make kustomize-check  # renders every kustomization
shellcheck scripts/*.sh
make console-check    # console: ESLint, TypeScript, Vitest, static export
make test-console     # console in Chromium against a fake API
```

Run these before every commit. Changes to the platform must also pass `make test-integration` and `make e2e`, the full install on k3d (about 70 minutes). Stop any other k3d cluster named `jazo` first, because they use the same ports. CI runs the fast tests on every pull request.

## Conventions

- **Languages**: code, identifiers, commit messages and file names in English. CLI messages, ADRs and most documentation are in French. English translations of the docs are welcome and go in a separate file.
- **Versions**: everything is pinned exactly in `platform-core/VERSIONS.md` (no ranges, no `latest`), and images must exist for amd64 and arm64. `test/policy` enforces it.
- **Architecture doc**: `docs/architecture.md` describes the real state of the project. A change that adds, removes or rewires a component, flow, port, secret, namespace or CLI command updates it in the same pull request, with a dated line in its journal.
- **Licence headers**: every source file starts with
  `SPDX-License-Identifier: AGPL-3.0-only` and `SPDX-FileCopyrightText: 2026 JAZO`.
  `test/policy` checks it.
- **Dependencies**: new dependencies must have a licence compatible with the AGPL-3.0 (see `docs/open-source/third-party-licenses.md`).
- **Commits**: small and focused, in the form `type(scope): summary`, for example `fix(operator): …` or `docs(readme): …`.

## Good first issues

Issues labelled [`good first issue`](../../labels/good%20first%20issue) are small and self-contained, and each one explains where to look. Comment on the issue to say you are taking it, so that two people do not work on the same thing.
