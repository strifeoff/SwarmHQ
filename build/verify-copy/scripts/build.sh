#!/bin/sh
# Builds the portable binaries: both programs for both desktop targets under
# portable/bin, with the version and commit stamp from scripts/version.sh.
# The portable contract is this script: copy the whole portable folder and
# the binaries run without Go.
set -eu
CDPATH= cd -- "$(dirname -- "$0")/.."

sh scripts/compile.sh portable/bin
# The double-clickable macOS app is a bonus of this machine, never part of
# the portable contract: make-app.sh skips itself on other systems.
sh scripts/make-app.sh
