# Security

## Reporting a vulnerability

Email **security@kubehero.io** with a description and steps to reproduce. We aim to reply within 2 business days.

Please do not open a public GitHub issue for a security report.

## Supported versions

Security fixes go into the latest release. Upgrade to it to get them; older releases are not patched.

| Version | Supported |
|---|---|
| Latest release | Yes |
| Anything older | No |

Fixed vulnerabilities are published as [GitHub security advisories](https://github.com/kubehero-io/platform/security/advisories) and noted in the [changelog](CHANGELOG.md).

## Scope

All components of this repository, the published container images and the Helm chart.

## Verifying what you run

Images and the chart are signed with cosign and ship SBOMs. The steps are in the [security runbook](https://kubehero.io/docs/security).

## Hall of fame

Reporters who want public credit are listed here once the issue is fixed and released.
