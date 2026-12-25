#!/usr/bin/env bash
#
# Usage: code-changed.sh <base-ref> <head-ref>
# Prints true or false.

set -euo pipefail

[ "$#" -eq 2 ] || {
	echo "usage: $0 <base-ref> <head-ref>" >&2
	exit 2
}

code_paths=(
	':(top,glob)**/*.go'
	':(top)go.mod'
	':(top)go.sum'
	':(top).github'
	':(top,glob).golangci*.yml'
	':(top)Makefile'
	':(top)SURFACE.txt'
	':(top)assets'
	':(top)cmd'
	':(top)component.yaml'
	':(top,glob)docs/design/mockups/**/*.jsx'
	':(top)examples'
	':(top)frontend'
	':(top)install.sh'
	':(top)internal'
	':(top)packaging'
	':(top)schema'
	':(top)scripts'
	':(top)skills'
)

if git diff --quiet --no-renames "$1...$2" -- "${code_paths[@]}"; then
	echo false
else
	echo true
fi
