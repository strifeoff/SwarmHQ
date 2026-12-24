#!/bin/sh
# Prints the build stamp of the project, one value per line: first the
# version, then the commit. The version comes from AGENTUM_VERSION, then from
# the VERSION file at the repository root, and defaults to 0.1.0. The commit
# is the short git hash, "-dirty" when the tree has changes, and "none"
# outside a git repository.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."

version=${AGENTUM_VERSION:-}
if [ -z "$version" ] && [ -f VERSION ]; then
    version=$(head -n 1 VERSION | tr -d ' \t\r')
fi
[ -n "$version" ] || version=0.1.0

if command -v git >/dev/null 2>&1; then
    if commit=$(git rev-parse --short HEAD 2>/dev/null) && [ -n "$commit" ]; then
        if [ -n "$(git status --porcelain 2>/dev/null)" ]; then
            commit="$commit-dirty"
        fi
    else
        commit=none
    fi
else
    commit=none
fi

printf '%s\n%s\n' "$version" "$commit"