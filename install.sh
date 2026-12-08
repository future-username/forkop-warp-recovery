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

arch=
if [ -r /etc/apk/arch ]; then
    arch=$(awk 'NF && $1 !~ /^#/ { print $1; exit }' /etc/apk/arch)
fi
# --print-arch reports the architecture compiled into apk itself.
arch=${arch:-$(apk --print-arch)}
key_name=forkop-warp-recovery.pem
key_sha=69f08229539e8497c549b53d8f6b6e71e8a1f36bc648d26bfdf80f09182508f9
trust_path=/etc/apk/keys/$key_name
case "$arch" in
    x86_64)
        target=x86-64
        bundle_sha=49bbffb9a38f57c48142b2cc453569bb564095258b4fcfabe85c7d184581013d
        core_sha=25bb2634156201829d4860d9c690a9c8ba014b3f63cf6111c14a25524290b0d2
        ;;
    aarch64_cortex-a53)
        target=mediatek-filogic
        bundle_sha=a5af83742eb0271773627267f0a5f5b98113b0a7cee6e6378cf377e6918ecea4
        core_sha=1c215f169a495e158491b8ff3416bc62c86dae809a9d377c720f0293ef3e674d
        ;;
    aarch64_generic)
        target=rockchip-armv8
        bundle_sha=3c041efe4826e776a3586ebceeace10438bababd237d10b2dbe90751a40fab8c
        core_sha=778c98553861ba196f0da712c404ba2d463917a50b4e8ed82254f55f92d7e577
        key_sha=86a2b95a9d4f23433d30bba6e17a4e2e1c469672408b57aecd3ca1f11a6f4ff6
        trust_path=/etc/apk/keys/forkop-warp-recovery-aarch64-generic.pem
        ;;
    mipsel_24kc)
        target=ramips-mt7621
        bundle_sha=ccf33a769f93101fd4d886b8bc4f6c5d9ee32bfdf01971f562356ff21bc72879
        core_sha=22f65ee014218c814ff4db228249c6a75a2aa6eaf0f236b80da464dee467e053
        ;;
    *) fail "unsupported APK architecture: $arch" ;;
esac

apk_version=0.1.0-r1
core_version=1.14.4-r1
core_installed=false
if apk info --exists sing-box-forkop >/dev/null 2>&1; then
    apk info --exists "sing-box-forkop=$core_version" >/dev/null 2>&1 ||
        fail "the installed sing-box-forkop version differs from $core_version"
    core_installed=true
fi

stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM

verify_sha() {
    printf '%s  %s\n' "$1" "$2" | sha256sum -c -
}

download() {
    curl --http1.1 -fsSL --proto '=https' --proto-redir '=https' \
        --connect-timeout 15 --max-time 120 --retry 2 --retry-all-errors -o "$1" "$2"
}

if [ -e "$trust_path" ]; then
    verify_sha "$key_sha" "$trust_path" ||
        fail "an unrelated signing key already occupies $trust_path"
fi

# Fetch dependencies before the Forkop lifecycle hooks can change networking.
set -- curl ca-bundle
if ! command -v unzip >/dev/null 2>&1; then
    set -- "$@" unzip
fi
apk update || apk update || fail "could not refresh the OpenWrt package indexes"
apk add "$@" || fail "could not install dependencies from OpenWrt repositories"

printf 'OpenWrt %s, APK architecture %s. Downloading %s.\n' "$DISTRIB_RELEASE" "$arch" "$target"
base=https://github.com/future-username/forkop-warp-recovery/releases/download/v$apk_version
download "$stage/bundle.zip" "$base/forkop-warp-recovery-v$apk_version-$target.zip" ||
    fail "could not download the release archive"
verify_sha "$bundle_sha" "$stage/bundle.zip" || fail "archive checksum mismatch"

if [ "$core_installed" = false ]; then
    core=https://github.com/ushan0v/sing-box-forkop/releases/download/v$core_version
    download "$stage/core.apk" "$core/sing-box-forkop_${core_version}_base_$arch.apk" ||
        fail "could not download sing-box-forkop"
    verify_sha "$core_sha" "$stage/core.apk" || fail "sing-box-forkop checksum mismatch"
fi

unzip -q "$stage/bundle.zip" -d "$stage"
cd "$stage/$target"
sha256sum -c SHA256SUMS || fail "package checksum mismatch"

set -- "./forkop_2.0.0-r1_noarch.apk" "./luci-app-forkop_2.0.0-r1_noarch.apk" \
    "./forkop-warp-recovery_${apk_version}_$arch.apk" "./luci-app-forkop-warp-recovery_${apk_version}_noarch.apk"
mkdir "$stage/keys"
verify_sha "$key_sha" "$key_name" || fail "signing key checksum mismatch"
cp "$key_name" "$stage/keys/"
apk --keys-dir "$stage/keys" verify "$@" || fail "APK signature verification failed"

if [ -f /etc/config/forkop ] || [ -f /etc/config/forkop_warp_recovery ]; then
    backup=$(mktemp -d /etc/forkop-warp-recovery-install.XXXXXX)
    for config in forkop forkop_warp_recovery; do
        if [ -f "/etc/config/$config" ]; then
            cp "/etc/config/$config" "$backup/"
        fi
    done
    printf 'Previous configuration saved to %s\n' "$backup"
fi

if [ "$core_installed" = false ]; then
    # The publisher supplies this core without an APK signature. Its bytes
    # were checked against the pinned upstream release digest above.
    apk add --allow-untrusted "$stage/core.apk" || fail "could not install sing-box-forkop"
fi
if [ ! -e "$trust_path" ]; then
    mkdir -p /etc/apk/keys
    cp "$key_name" "$trust_path"
    chmod 0644 "$trust_path"
fi
printf 'Installing Forkop and WARP recovery. Applying Forkop may briefly interrupt traffic.\n'
apk add "$@" || fail "APK installation failed"
printf 'Installed. In LuCI, open Services > Forkop > Sections and enable WARP auto-recovery on the chosen tunnel.\n'
