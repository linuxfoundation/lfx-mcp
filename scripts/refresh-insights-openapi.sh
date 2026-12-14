#!/bin/bash

# Copyright The Linux Foundation and contributors.
# SPDX-License-Identifier: MIT

# Regenerates internal/insightsspec/v1-alpha.json from the LFX Insights source.
# The served /v1-alpha/openapi.json needs a bearer token, but the Insights API
# builds the same document from code (api/scripts/export-openapi.ts), so the
# snapshot is generated from a checkout instead and no credential is involved.
#
# Usage: scripts/refresh-insights-openapi.sh [insights-ref]
# Requires git, node (the version in the insights .nvmrc) and pnpm.

set -euo pipefail

REF="${1:-main}"
REPO_URL="https://github.com/linuxfoundation/insights.git"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEST="${ROOT}/internal/insightsspec"

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

git -C "${WORK}" init -q insights
SRC="${WORK}/insights"
git -C "${SRC}" fetch -q --depth 1 "${REPO_URL}" "${REF}"
git -C "${SRC}" checkout -q FETCH_HEAD
SHA="$(git -C "${SRC}" rev-parse HEAD)"

(
	cd "${SRC}"
	pnpm install --frozen-lockfile --filter "./api..." --filter "./libs/**"
	pnpm --filter "./libs/**" -r build
	# A developer's API_PUBLIC_URL would leak into the document's links.
	cd api
	API_PUBLIC_URL="" pnpm openapi:export "${WORK}/openapi"
)

node -e '
const fs = require("node:fs");
const doc = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
fs.writeFileSync(process.argv[2], JSON.stringify(doc, null, 2) + "\n");
' "${WORK}/openapi/v1-alpha.json" "${DEST}/v1-alpha.json"

echo "linuxfoundation/insights@${SHA}" >"${DEST}/v1-alpha.source"
echo "Wrote ${DEST}/v1-alpha.json from linuxfoundation/insights@${SHA}"
