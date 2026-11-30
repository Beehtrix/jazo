# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem. Report it privately instead, in one of two ways:

1. **GitHub private vulnerability reporting**: on this repository, go to *Security* › *Report a vulnerability*.
2. **E-mail**: contact@jazo-groupe.fr, with "SECURITY" in the subject.

Include the affected version (`jazo version`), the profile (`local` or `cloud`), the steps to reproduce and the impact you observed. Please do not include real credentials or personal data.

## What happens next

- We acknowledge your report within **3 working days**.
- We confirm the problem and agree with you on a disclosure date, by default at most **90 days** after the report.
- We publish a fixed release and a GitHub security advisory, and we credit you unless you prefer to stay anonymous.

## Release signatures

Releases are signed with an SSH ed25519 key. Its fingerprint is `SHA256:SIWrmz6iJ+sJXTuMBVGh25RxvRQ3kY52l1eWVGBySfA`. The installation guide explains how to check it.

## Supported versions

Before 1.0, only the latest release receives security fixes. Customers with a support subscription get fixes on their certified release.

## Scope

In scope:
- the code of this repository: the CLI, the operator, `jazo-api`, the console and the `platform-core` manifests;
- the default configuration JAZO installs.

Vulnerabilities in upstream components (Keycloak, LiteLLM, Open WebUI, vLLM…) should be reported to their projects. Tell us as well if JAZO's configuration makes the problem worse.

Note that the `local` profile is meant for a single developer machine: its certificate authority and its secrets live in the cluster on purpose (see README).
