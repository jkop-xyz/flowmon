# Security

## Reporting a vulnerability

Report it privately through [GitHub's private vulnerability reporting](https://github.com/jkop-xyz/flowmon/security/advisories/new). Please don't open a public issue. Include the Flowmon version, what you found and how to reproduce it.

## Supported versions

Fixes go into the latest release. Update to it, for example by pulling `ghcr.io/jkop-xyz/flowmon:latest`.

## How dependencies are watched

- **Dependabot** opens a PR as soon as an advisory affects a Go module, an npm package, a GitHub Action or a base image that Flowmon uses. Other updates come weekly, at least a week after their release.
- **The Security workflow** runs govulncheck and `npm audit` on every change and every Monday.
