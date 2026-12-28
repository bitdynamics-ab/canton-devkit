#!/usr/bin/env bash
#
# Usage: code-changed.sh <base-ref> <head-ref>
# Prints true or false.

set -euo pipefail

[ "$#" -eq 2 ] || {
	echo "usage: $0 <base-ref> <head-ref>" >&2
	exit 2
}

non_code_paths=(
	':(top,exclude)docs'
	':(top,exclude)website'
	':(top,exclude).pi'
	':(top,exclude,glob)*.md'
)

unchanged() {
	git diff --quiet --no-renames "$range" -- "$@"
}

range="$1...$2"

if unchanged ':(top)' "${non_code_paths[@]}" && unchanged ':(top,glob)docs/design/mockups/**/*.jsx' && unchanged ':(top)CONTRIBUTING.md'; then
	echo false
else
	echo true
fi
