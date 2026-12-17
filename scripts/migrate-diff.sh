#!/usr/bin/env bash
# Generate a migration from the schema.sql of a module or of the engine.
# Usage: ATLAS_DEV_URL=postgres://... scripts/migrate-diff.sh <modules/name|engine> <semantic_name>
# ATLAS_DEV_URL must point at an empty scratch database: Atlas clears it.
set -euo pipefail
cd "$(dirname "$0")/.."
store="${1:?modules/<name> or engine required}/internal/store"
atlas() {
  docker run --rm --network host --user "$(id -u):$(id -g)" -v "$PWD/$store:/store" \
    arigaio/atlas:1.4.1-community migrate "$@" --dir "file:///store/migrations?format=goose"
}
mkdir -p "$store/migrations"
atlas diff "${2:?migration name required}" --to file:///store/schema.sql \
  --dev-url "${ATLAS_DEV_URL:?scratch database URL required}"
