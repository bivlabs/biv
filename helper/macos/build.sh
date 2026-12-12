#!/bin/sh
set -eu
cd "$(dirname "$0")"
product=biv-computer
case ${1-} in biv-computer|biv-video) product=$1; shift ;; esac
out=$product
case $# in
    0) ;;
    2) [ "$1" = --unsigned ] && [ ! -e "$2" ] || exit 2; out=$2 ;;
    *) echo 'Usage: build.sh [biv-computer|biv-video] [--unsigned NEW_PATH]' >&2; exit 2 ;;
esac
swift build -c release --product "$product"
bin=$(swift build -c release --show-bin-path)
install -m 755 "$bin/$product" "$out.new.$$"
mv -f "$out.new.$$" "$out"
