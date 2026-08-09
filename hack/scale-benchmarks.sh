#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

cd "${ROOT_DIR}"

go test ./pkg/discovery ./internal/proxy \
  -run '^$' \
  -bench 'Benchmark(Informer|ServiceDiscovery|RouteRegistry)' \
  -benchmem \
  -benchtime="${BENCHTIME:-1x}"
