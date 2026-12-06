#!/bin/bash
set -euo pipefail

# Extract multilingual release notes from upstream GitHub release, falling back
# to latest-linux.yml if the upstream GitHub release is unavailable.
# Collapsible <details>/<summary> blocks are unwrapped for direct display.
# Usage: ./scripts/extract-release-notes.sh <VERSION> [LATEST_YML_PATH]

VERSION="${1:?VERSION required}"
LATEST_YML="${2:-latest-linux.yml}"
UPSTREAM_REPO="${UPSTREAM_REPO:-yetone/alma-releases}"

format_release_notes() {
    python3 -c '
import re
import sys

text = sys.stdin.read().replace("\r\n", "\n").replace("\r", "\n")
text = re.sub(r"(?im)^[ \t]*<details(?:\s[^>]*)?>[ \t]*\n?", "", text)
text = re.sub(r"(?ims)^[ \t]*<summary>.*?</summary>[ \t]*\n?", "", text)
text = re.sub(r"(?im)^[ \t]*</details>[ \t]*\n?", "", text)
text = re.sub(r"\n{3,}", "\n\n", text).strip()
print(text)
'
}

NOTES=""
if command -v gh >/dev/null 2>&1; then
    if UPSTREAM_BODY=$(gh release view "v${VERSION}" --repo "$UPSTREAM_REPO" --json body -q .body 2>/dev/null); then
        if [[ -n "${UPSTREAM_BODY//[[:space:]]/}" ]]; then
            NOTES=$(printf '%s\n' "$UPSTREAM_BODY" | format_release_notes)
        fi
    fi
fi

if [[ -z "${NOTES//[[:space:]]/}" && -f "$LATEST_YML" ]]; then
    echo "Warning: Could not fetch release notes from ${UPSTREAM_REPO} v${VERSION}; falling back to ${LATEST_YML}" >&2
    NOTES=$(yq .releaseNotes "$LATEST_YML" | format_release_notes)
fi

if [[ -z "${NOTES//[[:space:]]/}" || "$NOTES" == "null" ]]; then
    NOTES="Release notes for Alma v${VERSION}"
fi

printf '%s\n' "$NOTES"
