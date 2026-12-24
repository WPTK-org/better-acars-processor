#!/usr/bin/env bash
# Scans the program for known vulnerabilities. The nightly and the release
# workflow both run this, so they scan with the same version.
set -euo pipefail

go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
"$(go env GOPATH)/bin/govulncheck" ./...
