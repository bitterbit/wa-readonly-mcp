#!/usr/bin/env bash
# Puts the pinned Tailwind standalone CLI at bin/tailwindcss (no Node needed), checking its
# sha256 against the values below. Used by `make css`. To upgrade: change VERSION and the
# sums (from the release's sha256sums.txt), run `make css`, commit the new style.css.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=v4.3.5
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64)          asset=tailwindcss-macos-arm64; sum=f3f4f5d1727e2b693b8f1c9a1492b5dd87008c86ea286bee1589cb458e6235fc ;;
  Darwin-x86_64)         asset=tailwindcss-macos-x64;   sum=a63702686a3ed048b3135d84a73be49ea9d47f880c9b20e54b3ef60934ad8cdf ;;
  Linux-x86_64)          asset=tailwindcss-linux-x64;   sum=e47695cee3f0d90623a91f3939b08bdee610eb5ad99340adff9d4145b284d6cc ;;
  Linux-aarch64|Linux-arm64) asset=tailwindcss-linux-arm64; sum=ffcd0d21dbd7c605dc12743ff0c0b47debc963c86b399674084c1c8f2c96ecad ;;
  *) echo "tailwind.sh: no pinned Tailwind binary for $(uname -s)-$(uname -m)" >&2; exit 1 ;;
esac

sha256() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

out=bin/tailwindcss
if [[ -x $out && $(sha256 "$out") == "$sum" ]]; then
  exit 0
fi
mkdir -p bin
tmp=$(mktemp -d bin/.tailwind.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
echo "tailwind.sh: downloading $asset $VERSION" >&2
curl -fsSL --retry 3 -o "$tmp/$asset" "https://github.com/tailwindlabs/tailwindcss/releases/download/$VERSION/$asset"
got=$(sha256 "$tmp/$asset")
if [[ $got != "$sum" ]]; then
  echo "tailwind.sh: sha256 mismatch for $asset: got $got, want $sum" >&2
  exit 1
fi
chmod +x "$tmp/$asset"
mv "$tmp/$asset" "$out"
