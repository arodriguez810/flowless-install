#!/usr/bin/env bash
# Compila Flowless Install para Windows, macOS y Linux y publica la versión, EN ESTA MÁQUINA:
# Go dentro de Docker y la subida con gh (cuenta arodriguez810). Nunca con GitHub Actions.
#
#   ./publicar.sh 0.2.5          (pruebas → compilar → tag → release «latest»)
#   ./publicar.sh 0.2.5 --sin-subir
set -euo pipefail
cd "$(dirname "$0")"

V="${1:-}"; V="${V#v}"
[[ "$V" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Uso: ./publicar.sh 0.2.5 [--sin-subir]" >&2; exit 2; }
SUBIR=1; [ "${2:-}" = "--sin-subir" ] && SUBIR=0
REPO="arodriguez810/flowless-install"
GO_IMG="golang:1.26"

if [ "$SUBIR" = 1 ]; then
  [ "$(gh api user --jq .login)" = "arodriguez810" ] || { echo "gh tiene que estar en la cuenta arodriguez810 (gh auth switch -u arodriguez810)" >&2; exit 1; }
  git diff --quiet && git diff --cached --quiet || { echo "Hay cambios sin commit: haz el commit primero." >&2; exit 1; }
  if gh release view "v$V" --repo "$REPO" >/dev/null 2>&1; then echo "La v$V ya está publicada." >&2; exit 1; fi
fi

echo "== Pruebas y compilación (Go en Docker) =="
rm -rf dist && mkdir -p dist
timeout 1200 docker run --rm -v "$PWD":/src -w /src -e CGO_ENABLED=0 -e V="$V" "$GO_IMG" sh -ec '
  test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
  go vet ./...
  GOOS=windows go vet ./...
  GOOS=darwin go vet ./...
  go test ./...
  build() { GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "-s -w -X main.Version=$V $4" -o "dist/$3" . ; }
  build windows amd64 flowless-install-windows-amd64.exe "-H=windowsgui"
  build windows arm64 flowless-install-windows-arm64.exe "-H=windowsgui"
  build darwin  arm64 flowless-install-macos-arm64 ""
  build darwin  amd64 flowless-install-macos-intel ""
  build linux   amd64 flowless-install-linux-amd64 ""
  build linux   arm64 flowless-install-linux-arm64 ""
  cd dist && sha256sum * > SHA256SUMS.txt'
ls -la dist

if [ "$SUBIR" = 0 ]; then echo "Sin subir: dist/"; exit 0; fi

echo "== Publicando v$V =="
git tag "v$V"
git -c credential.helper= -c 'credential.helper=!gh auth git-credential' push -q origin HEAD "v$V"
gh release create "v$V" dist/* --repo "$REPO" --title "Flowless Install v$V" --notes-file NOTAS.md --latest
echo "Listo: https://github.com/$REPO/releases/tag/v$V"
