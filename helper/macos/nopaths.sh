#!/bin/sh
set -eu
repo=$(cd "$(dirname "$0")/../.." && pwd -P)

holds_path() {
    program=$1
    set -- -e "$repo/"
    case ${HOME:-} in
        ''|/) ;;
        *) set -- "$@" -e "${HOME%/}/" ;;
    esac
    LC_ALL=C grep -a -q -F "$@" -- "$program"
}

status=0
for program do
    if holds_path "$program"; then
        printf '%s holds a path of this computer.\n' "$program" >&2
        status=1
    else
        [ "$?" -eq 1 ] || status=1
    fi
done
exit "$status"
