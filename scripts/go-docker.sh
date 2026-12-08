#!/usr/bin/env bash
# Runs Go commands in a Linux container: Windows Smart App Control blocks unsigned
# Go-built executables on the dev machine, so `go test`/`go vet` cannot run natively.
# Usage: scripts/go-docker.sh go test ./...
#        PORTS="-p 127.0.0.1:8090:8090" scripts/go-docker.sh go run ./cmd/begbeglatex
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd -W 2>/dev/null || pwd)"

# MSYS would otherwise rewrite /src and /go paths into Windows paths.
MSYS_NO_PATHCONV=1 exec docker run --rm ${PORTS:-} \
  -v "$root:/src" -w /src \
  -v begbeg-gomod:/go/pkg/mod \
  -v begbeg-gocache:/root/.cache/go-build \
  -v begbeg-tectonic:/root/.cache/tectonic \
  -e CGO_ENABLED="${CGO_ENABLED:-0}" \
  golang:1.27 "$@"
