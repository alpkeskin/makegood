#!/bin/sh
# Builds every release, with the web UI, into dist/. Needs Go and Node. Usage: scripts/build.sh v0.1.0
set -eu
version=${1:?usage: scripts/build.sh VERSION}

# notices OS ARCH prints the licenses of everything compiled into the program.
notices() {
  echo "makegood contains the modules below. The Go standard library, which it also"
  echo "contains, has the same license as golang.org/x/sys."
  modules=$(CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/makegood)
  echo "$modules" | sort -u | while read -r path v where; do
    [ -f "$where/LICENSE" ] || { echo "$path has no LICENSE file" >&2; exit 1; }
    for f in "$where"/LICENSE* "$where"/NOTICE*; do
      [ -f "$f" ] || continue
      printf '\n==== %s %s: %s ====\n\n' "$path" "$v" "$(basename "$f")"
      cat "$f"
    done
  done
  printf '\n==== The web UI ====\n\n'
  cat ui/dist/client/licenses.md
  # Fonts and styles, which the list above does not know.
  for name in @fontsource-variable/archivo @fontsource-variable/martian-mono tailwindcss tw-animate-css; do
    printf '\n==== %s ====\n\n' "$name"
    cat "ui/node_modules/$name/LICENSE"
  done
}

npm --prefix ui ci
npm --prefix ui run build
go test -tags ui ./ui

rm -rf dist
mkdir dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*} arch=${target#*/}
  dir=dist/makegood_${version}_${os}_${arch}
  bin=makegood
  [ "$os" = windows ] && bin=makegood.exe
  mkdir "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -tags ui -trimpath \
    -ldflags "-s -w -X github.com/alpkeskin/makegood/internal/cli.Version=$version" -o "$dir/$bin" ./cmd/makegood
  cp LICENSE "$dir/"
  # The README needs its images and the docs, so point to them instead.
  cat >"$dir/README.txt" <<EOF
makegood $version

Try it:         ./$bin demo
Documentation:  https://github.com/alpkeskin/makegood/tree/$version#readme
EOF
  notices "$os" "$arch" >"$dir/THIRD_PARTY_LICENSES.txt"
  tar -C dist -czf "$dir.tar.gz" "$(basename "$dir")"
  rm -r "$dir"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum *.tar.gz; else shasum -a 256 *.tar.gz; fi > checksums.txt
