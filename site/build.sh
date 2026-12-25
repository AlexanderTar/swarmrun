#!/bin/sh
# Build the swarmrun.dev site into site/dist/ (or $DIST, which tests use to build in parallel without sharing a directory).
# Copies site/ (every page in site/*.html and the guides in site/guides/) plus the generated tokens and fonts; the page uses
# tokens only. dist/install.sh is the one-line installer served at /install.sh,
# dist/changelog.html the changelog built from site/releases.json by scripts/gen-changelog.mjs,
# dist/social-preview.png the social card served at /social-preview.png (og:image).
# The card's tracked source is site/assets/social-preview.png (kept in sync with
# assets/social-preview.png by assets/build-social-preview.sh) so that a
# social-card-only commit still touches site/ and the Pages workflow's path filter deploys it.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="${DIST:-$ROOT/site/dist}"

rm -rf "$DIST"
mkdir -p "$DIST/assets" "$DIST/fonts" "$DIST/guides"

cp "$ROOT/site/"*.html "$ROOT/site/styles.css" "$DIST/"
cp "$ROOT/design/tokens.css" "$DIST/tokens.css"
cp "$ROOT/design/fonts/"*.woff2 "$DIST/fonts/"
cp "$ROOT/site/assets/"* "$DIST/assets/"
cp "$ROOT/site/install.sh" "$DIST/install.sh"
cp "$ROOT/site/guides/"*.html "$DIST/guides/"
cp "$ROOT/site/assets/social-preview.png" "$DIST/social-preview.png"
cp "$ROOT/site/robots.txt" "$ROOT/site/sitemap.xml" "$ROOT/site/llms.txt" "$ROOT/site/favicon.ico" "$DIST/"
# changelog.html is generated from the committed site/releases.json (offline);
# refresh that file with `node scripts/gen-changelog.mjs --fetch`.
node "$ROOT/scripts/gen-changelog.mjs" --out "$DIST/changelog.html"

printf 'site/dist built\n'
