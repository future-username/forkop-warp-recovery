#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
set -eu
umask 077

fail() {
    printf 'Forkop WARP Recovery: %s\n' "$*" >&2
    exit 1
}

[ "$(id -u)" -eq 0 ] || fail "run as root on the router"
[ -r /etc/openwrt_release ] || fail "OpenWrt 25.12.5 or 25.12.6 is required"
. /etc/openwrt_release
case "${DISTRIB_RELEASE:-}" in
    25.12.5|25.12.6) ;;
    *) fail "supported OpenWrt releases: 25.12.5 and 25.12.6 (found ${DISTRIB_RELEASE:-unknown})" ;;
esac
command -v apk >/dev/null 2>&1 || fail "the apk package manager is required"
apk info --exists forkop luci-app-forkop >/dev/null 2>&1 || fail "install official Forkop and its LuCI app first"
[ "$(/usr/bin/forkop show_version)" = 2.0.0 ] || fail "Forkop 2.0.0 is required"
apk info --exists 'sing-box-forkop=1.14.4-r1' >/dev/null 2>&1 || fail "sing-box-forkop 1.14.4-r1 from Forkop is required"
if grep -Fq 'forkop-warp-recovery/probes.uc' /usr/lib/forkop/singbox/generator.uc ||
    grep -Fq 'forkopRecoveryWidget' /www/luci-static/resources/view/forkop/main.js; then
    fail "legacy v0.1.0 modified Forkop. Restore the official packages before installing the add-on. See the README"
fi

arch=
if [ -r /etc/apk/arch ]; then
    arch=$(awk 'NF && $1 !~ /^#/ { print $1; exit }' /etc/apk/arch)
fi
arch=${arch:-$(apk --print-arch)}
case "$arch" in
    x86_64) target=x86-64; bundle_sha=60ee9124da59b87a7dc4258ed1987e29385a5e62e8908f9d4abd081a747f8273 ;;
    aarch64_cortex-a53) target=mediatek-filogic; bundle_sha=4b13995446aa19cd7ccfe6561b435ef0c5d2e83a5aafb49efaeb0b259d21ecea ;;
    aarch64_generic) target=rockchip-armv8; bundle_sha=f02fba0895790c95ab3cfe122b4e47bb1f64d0488523a35fdea24fefb73d4ad9 ;;
    mipsel_24kc) target=ramips-mt7621; bundle_sha=f2b993468fa7a8cbd41a486344d6b433e6d09d4f435ddaae8ca96dff45d0f761 ;;
    *) fail "unsupported APK architecture: $arch" ;;
esac

apk_version=0.1.1-r1
key_name=forkop-warp-recovery.pem
key_sha=b6f88c76079b5114859597d8048cc5439bbb56ffd206cd398769f51d9819b118
trust_path=/etc/apk/keys/forkop-warp-recovery-addon.pem
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM

verify_sha() {
    printf '%s  %s\n' "$1" "$2" | sha256sum -c -
}

if [ -e "$trust_path" ]; then
    verify_sha "$key_sha" "$trust_path" || fail "an unrelated signing key already occupies $trust_path"
fi
if ! command -v curl >/dev/null 2>&1 || ! command -v unzip >/dev/null 2>&1; then
    apk update || apk update || fail "could not refresh the OpenWrt package indexes"
    apk add curl unzip ca-bundle || fail "could not install download dependencies"
fi

printf 'OpenWrt %s, APK architecture %s. Downloading %s.\n' "$DISTRIB_RELEASE" "$arch" "$target"
base=https://github.com/future-username/forkop-warp-recovery/releases/download/v$apk_version
curl --http1.1 -fsSL --proto '=https' --proto-redir '=https' \
    --connect-timeout 15 --max-time 120 --retry 2 --retry-all-errors \
    -o "$stage/bundle.zip" "$base/forkop-warp-recovery-v$apk_version-$target.zip" ||
    fail "could not download the release archive"
verify_sha "$bundle_sha" "$stage/bundle.zip" || fail "archive checksum mismatch"
unzip -q "$stage/bundle.zip" -d "$stage"
cd "$stage/$target"
sha256sum -c SHA256SUMS || fail "package checksum mismatch"
set -- "./forkop-warp-recovery_${apk_version}_$arch.apk" "./luci-app-forkop-warp-recovery_${apk_version}_noarch.apk"
mkdir "$stage/keys"
verify_sha "$key_sha" "$key_name" || fail "signing key checksum mismatch"
cp "$key_name" "$stage/keys/"
apk --keys-dir "$stage/keys" verify "$@" || fail "APK signature verification failed"

if [ ! -e "$trust_path" ]; then
    mkdir -p /etc/apk/keys
    cp "$key_name" "$trust_path"
    chmod 0644 "$trust_path"
fi
apk add "$@" || fail "add-on installation failed"
printf 'Installed. In LuCI, open Services > Forkop WARP Recovery.\n'
