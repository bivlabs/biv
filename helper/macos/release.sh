#!/bin/sh
set -eu
usage() {
    echo 'Usage: release.sh [--dry-run] [--timestamp] [--notarize PROFILE] RELEASE_DIR INSTALLER' >&2
    exit 2
}
dry=false timestamp=--timestamp=none profile=
while [ "$#" -gt 0 ]; do
    case $1 in
        --dry-run) dry=true ;;
        --timestamp) timestamp=--timestamp ;;
        --notarize) [ "$#" -ge 2 ] || usage; profile=$2; shift ;;
        -*) usage ;;
        *) break ;;
    esac
    shift
done
[ "$#" -eq 2 ] || usage
release=$1 installer=$2
case $release in /*) ;; *) release=$PWD/$release ;; esac
case $installer in /*) ;; *) installer=$PWD/$installer ;; esac
: "${BIV_RELEASE_IDENTITY:?Set the Developer ID Application identity}"
: "${BIV_TEAM_ID:?Set the signing team ID}"
case "$BIV_TEAM_ID" in *[!A-Z0-9]*|'') echo 'Expected a team ID of capital letters and digits.' >&2; exit 2 ;; esac
if [ -n "$profile" ] && [ "$timestamp" != --timestamp ]; then
    echo 'Notarization needs a secure timestamp: add --timestamp.' >&2
    exit 2
fi
repo=$(cd "$(dirname "$0")/../.." && pwd -P)

run() {
    if "$dry"; then
        printf '%s' "$1"; shift
        for arg do printf ' [%s]' "$arg"; done
        printf '\n'
    else
        "$@"
    fi
}
stage=./.release-preview
if ! "$dry"; then
    stage=$(mktemp -d "${TMPDIR:-/tmp}/biv-release.XXXXXX")
    trap 'rm -rf "$stage"' 0
    trap 'exit 1' HUP INT TERM
fi
programs="$stage/arm64"
run mkdir -p "$programs"
run env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 GOWORK=off go build -C "$repo" -trimpath -ldflags=-s\ -w -o "$programs/biv" ./cmd/biv
run env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 GOWORK=off go build -C "$repo/core" -trimpath -ldflags=-s\ -w -o "$programs/biv-core" ./cmd/biv-core
run "$repo/helper/macos/build.sh" --unsigned "$programs/biv-computer"
run "$repo/helper/macos/build.sh" biv-video --unsigned "$programs/biv-video"
run strip -S "$programs/biv-computer" "$programs/biv-video"
for name in biv biv-core biv-computer biv-video; do
    run codesign --force --options runtime "$timestamp" --identifier "$name" --sign "$BIV_RELEASE_IDENTITY" "$programs/$name"
done
run "$repo/helper/macos/nopaths.sh" "$programs/biv" "$programs/biv-core" "$programs/biv-computer" "$programs/biv-video"
run env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 GOWORK=off go test -C "$repo/core" -c -o "$stage/documents.test" ./internal/documents
run codesign --force --options runtime "$timestamp" --identifier documents.test --sign "$BIV_RELEASE_IDENTITY" "$stage/documents.test"
run env -C "$repo/core/internal/documents" "$stage/documents.test"
notarized=
if [ -n "$profile" ]; then
    run ditto -c -k "$programs" "$stage/notarize.zip"
    if "$dry"; then
        run xcrun notarytool submit "$stage/notarize.zip" --keychain-profile "$profile" --wait --output-format plist
    else
        status=$(xcrun notarytool submit "$stage/notarize.zip" --keychain-profile "$profile" --wait --output-format plist |
            plutil -extract status raw -o - -)
        [ "$status" = Accepted ] || { echo "Notarization was not accepted: $status" >&2; exit 1; }
    fi
    notarized=-notarized
fi
run env GOWORK=off go run -C "$repo" ./internal/release/cmd/bundle -from "$stage" -dir "$release" \
    -installer "$installer" -script "$repo/install.sh" -team "$BIV_TEAM_ID" ${notarized:+"$notarized"}
