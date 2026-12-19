#!/bin/sh
# Run from the repository root with the same build environment as the binary.
set -eu

cat internal/ui/dist/dashboard-notices.txt
printf '\n\n=== Go ===\n\n'
root=$(go env GOROOT)
if [ -f "$root/LICENSE" ]; then
  cat "$root/LICENSE"
else
  # Homebrew installs the license alongside libexec.
  cat "$root/../LICENSE"
fi
cat "$root/PATENTS"

# Collect only modules used by this target. Never include local paths in the output.
modules=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/conduit)
printf '%s\n' "$modules" | LC_ALL=C sort -u | while read -r module version dir; do
  printf '\n\n=== %s %s ===\n\n' "$module" "$version"
  if [ -f "$dir/LICENSE" ]; then
    cat "$dir/LICENSE"
  elif [ -f "$dir/LICENSE.txt" ]; then
    cat "$dir/LICENSE.txt"
  else
    echo "Missing license for $module $version" >&2
    exit 1
  fi
  for file in NOTICE COPYRIGHT PATENTS; do
    if [ -f "$dir/$file" ]; then
      printf '\n'
      cat "$dir/$file"
    fi
  done
done
