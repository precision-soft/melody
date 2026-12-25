# Security Policy

## Supported versions

Melody is developed as parallel module lines. **v3 is the actively maintained version**; v1 and v2 are in maintenance mode and receive security fixes and patch-level defect fixes through 2027-08-17 and 2027-09-08 respectively — eighteen months from the release of the major that replaced each, the rule and the dates being in the version table of [`README.md`](./README.md#versions--project-status).

**Every supported line receives security fixes**, whether it is actively maintained or feature-frozen; that is what the maintenance mode is for. Which lines those are, when each was released and the date its support ends is one table, in [`README.md`](./README.md#versions--project-status) — it is not repeated here, so the two cannot drift apart.

Security fixes are applied to every line still inside its support window. Other defect fixes are back-ported to v1 and v2 when they fit a patch release; new features land on v3 only, up to v3.14.0, its last feature release, and target v4 after it (see [`CONTRIBUTING.md`](./CONTRIBUTING.md)).

## The Go toolchain you build with

The `go` line of a v1, v2 or v3 Melody module is the lowest version that compiles it, not the lowest free of advisories; the fourth major's modules declare `go 1.26.0`, raised so they can require the dependency versions that fix the advisories filed against them. Either way, a standard-library fix reaches your binary only through the toolchain that builds it. Four `net/http` HTTP/2 advisories (GO-2026-6603, GO-2026-6611, GO-2026-6612, GO-2026-6617) are fixed from Go 1.26.9, and from 1.27.2 on the 1.27 line, so an application that serves HTTP/2 directly must be built with one of those, whatever the `go` line says. A server behind a proxy that terminates HTTP/2 is not reached by them.

## Reporting a vulnerability

**Do not open a public issue, pull request, or discussion for security-sensitive reports.**

Please report vulnerabilities privately through GitHub's private vulnerability reporting:

1. Go to the repository's **Security** tab.
2. Select **Report a vulnerability**.
3. Provide the details below.

Include in your report:

- The affected version lines and the tag or commit.
- Go version and operating system.
- A minimal reproduction (proof of concept where possible).
- The observed impact and your assessment of severity.
- Any relevant logs or stack traces (redact secrets).

## Disclosure process

- We will acknowledge a valid report and begin assessment.
- We aim to confirm the issue, prepare a fix, and coordinate a release across the supported version lines.
- Please give us a reasonable window to ship a fix before any public disclosure.
