#!/bin/sh
# Checks the web UI in Chromium and WebKit, in a container without a network. Arguments go to `playwright test`:
#   e2e/run.sh keyboard.spec.js --project webkit -g "long draft"
# UI is another ui_static to check, BEFORE an earlier one that has to look the same (look.spec.js).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
page() { [ -r "$1/index.html" ] || { echo "$1 has no page" >&2; exit 2; }; (cd "$1" && pwd); }
ui=$(page "${UI:-$here/../cmd/klax/ui_static}")
before=${BEFORE:+$(page "$BEFORE")}
image=$(BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker build --quiet "$here") # with an attestation every build leaves one more image
play() {
  docker run --rm --init --network none --user "$(id -u):$(id -g)" -e HOME=/tmp -e FORCE_COLOR=0 -e PASS="$pass" \
    -v "$ui:/ui:ro" ${before:+-v "$before:/before:ro"} -v "$here:/e2e/checks:ro" ${out:+-v "$out:/out"} \
    "$image" npx playwright test -c checks "$@"
}
out='' pass=''
play --list "$@" >/dev/null # no tests found is an error
out=$(mktemp -d "${TMPDIR:-/tmp}/klax-e2e.XXXXXXXX")
failed=0
for pass in rest alone; do play --pass-with-no-tests "$@" || failed=1; done
# A test that has passed at last leaves its failed attempts as well.
if [ -n "$(find "$out" -mindepth 2 -type d)" ]; then echo "what the failed attempts have left: $out"; else rm -r "$out"; fi
exit $failed
