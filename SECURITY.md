# Security

OPW is a developer preview. Use synthetic messages while evaluating this release. Never expose a node console, its full launch link, a ledger, a private key, a payment capability or an inference engine to the public internet.

Please use [private vulnerability reporting](https://github.com/New1Direction/OPW/security/advisories/new) for security issues. Include a version and a minimal reproduction with disposable data. Keep real credentials, chat transcripts, attestation material and personal information out of reports, issues and pull requests.

If a credential was exposed, revoke or rotate it at the issuer immediately. Deleting a file or commit alone cannot revoke a credential.

See the [protocol trust boundaries](PROTOCOL.md#trust-and-interoperability) and [hardware verification limits](operations/verification.md) before testing a provider.

## Before publishing a release

Run `./scripts/check.sh` in a clean checkout. With Gitleaks and govulncheck installed, run `./scripts/security.sh` against the release commit. It checks the local Git history and queries the public Go and npm advisory services. Scan and unpack the actual release archives separately. Check that the Go version embedded in each binary matches the patched toolchain used in testing. Scanners can miss vulnerabilities and credentials.
