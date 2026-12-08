#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
set -eu

if [ "$#" -ne 3 ]; then
    echo "Usage: $0 TARGET SIGNING_KEY OUTPUT_DIR" >&2
    exit 2
fi

case "$1" in
    x86/64)
        arch=x86_64 goarch=amd64
        sha=1864152619092e781fa36a401960c8e9ae42d6a364c44ee5f0b197ca5f3c0fcc
        ;;
    mediatek/filogic)
        arch=aarch64_cortex-a53 goarch=arm64
        sha=1c04ac47bdfc361d6aab299eb520d570e368013dedcb8d29cf39dc7168ae642e
        ;;
    rockchip/armv8)
        arch=aarch64_generic goarch=arm64
        sha=2a45cbfa7e6cce588d006039205afba03bd242e90d2df4dc442920716a642ce0
        ;;
    ramips/mt7621)
        arch=mipsel_24kc goarch=mipsle
        sha=e4e3f25962ddf3ed55207fed456ecd1d6e55f3482c976b3183a640df6ef0adf0
        ;;
    *) echo "Unknown OpenWrt target: $1" >&2; exit 2 ;;
esac
target=$1
key=$(realpath "$2")
mkdir -p "$3"
output=$(realpath "$3")
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT

tag=$(printf '%s' "$target" | tr / -)
base="openwrt-sdk-25.12.6-${tag}_gcc-14.3.0_musl.Linux-x86_64"
curl --http1.1 -fsSL --connect-timeout 15 --max-time 300 --retry 3 --retry-all-errors \
    "https://downloads.openwrt.org/releases/25.12.6/targets/$target/$base.tar.zst" -o "$stage/sdk.tar.zst"
printf '%s  %s\n' "$sha" "$stage/sdk.tar.zst" | sha256sum -c -
tar --zstd -xf "$stage/sdk.tar.zst" -C "$stage" "$base/staging_dir/host/"
sdk_apk="$stage/$base/staging_dir/host/bin/apk"
git clone -q --branch 2.0.0 --depth 1 https://github.com/ushan0v/forkop.git "$stage/forkop"
node "$root/scripts/patch-forkop.mjs" "$stage/forkop"
(
    cd "$root"
    GOOS=linux GOARCH="$goarch" GOMIPS=softfloat CGO_ENABLED=0 GOPROXY=off \
        go build -trimpath -buildvcs=false -ldflags="-s -w" -o "$stage/recovery" ./forkop-warp-recovery/src
)
if [ "$(id -u)" -eq 0 ]; then
    sh "$root/scripts/package-apk.sh" "$sdk_apk" "$stage/forkop" "$arch" "$stage/recovery" "$key" "$output"
else
    sudo -n sh "$root/scripts/package-apk.sh" "$sdk_apk" "$stage/forkop" "$arch" "$stage/recovery" "$key" "$output"
fi
