#!/usr/bin/env bash
set -euo pipefail

# Bumps gapp version across all manifests, scaffold templates, and docs.
# Usage: ./scripts/release.sh <new-version>   (e.g. ./scripts/release.sh 0.9.0 or 1.0.0)

NEW_VER="${1:-}"
if [[ ! "$NEW_VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "usage: $0 <semver>  (e.g. 0.9.0 or 1.0.0)" >&2
  exit 1
fi

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

OLD_VER="$(node -p "require('./client/package.json').version")"
if [[ "$OLD_VER" == "$NEW_VER" ]]; then
  echo "Already at version $NEW_VER" >&2
  exit 1
fi

echo "==> Bumping gapp: $OLD_VER -> $NEW_VER"

FILES=(
  client/package.json
  react/package.json
  rust/Cargo.toml
  rust/gapp-build/Cargo.toml
  kotlin/build.gradle.kts
  docs/server/go.mod
  examples/with-auth/server/go.mod
  conformance/app/go-server/go.mod
  cmd/gapp/scaffold/templates/ios/Package.swift.tmpl
  cmd/gapp/scaffold/templates/kotlin/build.gradle.kts.tmpl
  cmd/gapp/scaffold/templates/react/client/package.json.tmpl
  cmd/gapp/scaffold/templates/vanilla/client/package.json.tmpl
  cmd/gapp/scaffold/templates/rust-server/server/Cargo.toml.tmpl
  cmd/gapp/scaffold/templates/shared/server/go.mod.tmpl
  README.md
  docs/client/src/components/LandingPage.tsx
  docs/server/content/02-quick-start.md
  docs/server/content/11-rust.md
  docs/server/content/15-swift.md
  docs/server/content/16-kotlin.md
  docs/server/content/19-cli.md
)

for f in "${FILES[@]}"; do
  if [[ -f "$f" ]]; then
    node -e '
      const fs = require("fs");
      const [file, oldV, newV] = process.argv.slice(1);
      const src = fs.readFileSync(file, "utf8");
      const re = new RegExp(oldV.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "g");
      fs.writeFileSync(file, src.replace(re, newV));
    ' "$f" "$OLD_VER" "$NEW_VER"
  fi
done

# Update workspace versions inside package-lock.json without dropping platform optional deps
node -e '
  const fs = require("fs");
  const [oldV, newV] = process.argv.slice(1);
  const lock = JSON.parse(fs.readFileSync("package-lock.json", "utf8"));
  for (const key of ["client", "react", "node_modules/@gapp/client", "node_modules/@gapp/react"]) {
    if (lock.packages?.[key]?.version === oldV) lock.packages[key].version = newV;
  }
  if (lock.packages?.react?.dependencies?.["@gapp/client"] === "^" + oldV) {
    lock.packages.react.dependencies["@gapp/client"] = "^" + newV;
  }
  fs.writeFileSync("package-lock.json", JSON.stringify(lock, null, 2) + "\n");
' "$OLD_VER" "$NEW_VER"

echo "==> Remaining occurrences of $OLD_VER (should only be CHANGELOG.md or historical notes):"
git grep -n "${OLD_VER//./\\.}" -- ':!package-lock.json' ':!**/go.sum' || true

cat <<EOF

==> Next steps after reviewing 'git diff':
  1. Update CHANGELOG.md (move Unreleased items under ## v${NEW_VER})
  2. git add -A && git commit -m "Release v${NEW_VER}" && git push origin HEAD:main
  3. git tag v${NEW_VER} && git tag cmd/gapp/v${NEW_VER}
  4. git push origin v${NEW_VER} cmd/gapp/v${NEW_VER}
  5. npm run build && npm publish --workspace=client --access public && npm publish --workspace=react --access public
  6. (cd rust && cargo publish) && (cd rust/gapp-build && cargo publish)
  7. Warm JitPack: curl -s https://jitpack.io/com/github/germtb/gapp/v${NEW_VER}/gapp-v${NEW_VER}.pom >/dev/null
EOF
