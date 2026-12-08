#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
set -eu

if [ "$#" -ne 6 ]; then
    echo "Usage: $0 SDK_APK PATCHED_FORKOP APK_ARCH BINARY SIGNING_KEY OUTPUT_DIR" >&2
    exit 2
fi

apk=$1
upstream=$2
arch=$3
binary=$4
key=$5
out=$6
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
mkdir -p "$out" "$stage/backend" "$stage/app" "$stage/daemon" "$stage/widgets" "$stage/scripts" "$stage/keys"

[ "$(id -u)" -eq 0 ] || { echo "Run inside fakeroot, unshare -r, or a build container" >&2; exit 1; }
grep -q 'forkop-warp-recovery/probes.uc' "$upstream/forkop/files/usr/lib/singbox/generator.uc"
grep -q 'forkopRecoveryWidget' "$upstream/luci-app-forkop/htdocs/luci-static/resources/view/forkop/main.js"
openssl pkey -in "$key" -pubout -out "$stage/keys/forkop-warp-recovery.pem"

files="$upstream/forkop/files"
mkdir -p "$stage/backend/usr/lib/forkop" "$stage/backend/usr/share/forkop"
for path in etc/config/forkop etc/init.d/forkop etc/init.d/forkop-state usr/bin/forkop \
    lib/upgrade/keep.d/forkop usr/share/nftables.d/chain-pre/input/forkop.nft; do
    mkdir -p "$stage/backend/$(dirname "$path")"
    cp "$files/$path" "$stage/backend/$path"
done
cp -R "$files/usr/lib/." "$stage/backend/usr/lib/forkop/"
cp "$files/etc/config/forkop" "$stage/backend/usr/share/forkop/default-config"
sed -i 's/__COMPILED_VERSION_VARIABLE__/2.0.0/g' "$stage/backend/usr/lib/forkop/core/constants.uc"

mkdir -p "$stage/app/www"
cp -R "$upstream/luci-app-forkop/htdocs/." "$stage/app/www/"
cp -R "$upstream/luci-app-forkop/root/." "$stage/app/"
sed -i 's/__COMPILED_VERSION_VARIABLE__/2.0.0/g' "$stage/app/www/luci-static/resources/view/forkop/main.js"

cp -R "$root/forkop-warp-recovery/files/." "$stage/daemon/"
mkdir -p "$stage/daemon/usr/sbin"
cp "$binary" "$stage/daemon/usr/sbin/forkop-warp-recovery"
mkdir -p "$stage/widgets/www"
cp -R "$root/luci-app-forkop-warp-recovery/htdocs/." "$stage/widgets/www/"
cp -R "$root/luci-app-forkop-warp-recovery/root/." "$stage/widgets/"

find "$stage/backend" "$stage/app" "$stage/daemon" "$stage/widgets" -type d -exec chmod 0755 {} +
find "$stage/backend" "$stage/app" "$stage/daemon" "$stage/widgets" -type f -exec chmod 0644 {} +
chmod 0755 "$stage/backend/etc/init.d/forkop" "$stage/backend/etc/init.d/forkop-state" "$stage/backend/usr/bin/forkop"
for dir in "$stage/app/usr/libexec/rpcd" "$stage/app/etc/uci-defaults"; do
    if [ -d "$dir" ]; then find "$dir" -type f -exec chmod 0755 {} +; fi
done
chmod 0755 "$stage/daemon/etc/init.d/forkop-warp-recovery" "$stage/daemon/usr/sbin/forkop-warp-recovery"
chmod 0755 "$stage/widgets/usr/libexec/rpcd/forkop-warp-recovery"

cat > "$stage/scripts/backend-pre" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
exec /usr/bin/forkop package_prerm "$1"
EOF
cat > "$stage/scripts/backend-post" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
FORKOP_LIB=/usr/lib/forkop ucode -L /usr/lib/forkop /usr/lib/forkop/config/migration.uc migrate || exit $?
FORKOP_BYTECODE_VALIDATION_TTL=0 exec /usr/bin/forkop package_postinst
EOF
cat > "$stage/scripts/daemon-pre" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
/etc/init.d/forkop-warp-recovery stop || exit $?
if [ "$1" = remove ]; then /etc/init.d/forkop-warp-recovery disable; fi
EOF
cat > "$stage/scripts/daemon-post" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
/etc/init.d/forkop-warp-recovery enable && /etc/init.d/forkop-warp-recovery start
EOF
cat > "$stage/scripts/rpc-post" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
/etc/init.d/rpcd reload || /etc/init.d/rpcd restart
EOF
cat > "$stage/scripts/app-post" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
/usr/bin/forkop luci_postinst
EOF
cat > "$stage/scripts/app-pre" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
/usr/bin/forkop luci_prerm
EOF
for side in upgrade remove; do
    for package in daemon backend; do
        printf "#!/bin/sh\nexec /bin/sh -s %s <<'FORKOP_SCRIPT'\n" "$side" > "$stage/scripts/$package-$side"
        cat "$stage/scripts/$package-pre" >> "$stage/scripts/$package-$side"
        printf 'FORKOP_SCRIPT\n' >> "$stage/scripts/$package-$side"
    done
done
chmod 0755 "$stage/scripts/"*

package() {
    name=$1 version=$2 target=$3 directory=$4 conffile=$5 depends=$6
    shift 6
    meta="$directory/lib/apk/packages"
    mkdir -p "$meta"
    (cd "$directory" && find . -type f ! -path './lib/apk/packages/*' | LC_ALL=C sort | sed 's#^\./#/#') > "$meta/$name.list"
    if [ -n "$conffile" ]; then
        echo "$conffile" > "$meta/$name.conffiles"
        printf '%s %s\n' "$conffile" "$(sha256sum "$directory$conffile" | awk '{ print $1 }')" > "$meta/$name.conffiles_static"
    fi
    file="$out/${name}_${version}_${target}.apk"
    "$apk" mkpkg --files "$directory" --output "$file" \
        -I "name:$name" -I "version:$version" -I "arch:$target" -I "description:$name for OpenWrt" \
        -I 'license:GPL-2.0-or-later' -I 'origin:forkop-warp-recovery' -I "depends:$depends" "$@"
    "$apk" --allow-untrusted adbsign --sign-key "$key" "$file"
    "$apk" --keys-dir "$stage/keys" verify "$file"
    "$apk" adbdump "$file" | grep -Fx "  name: $name" >/dev/null
}

package forkop 2.0.0-r1 noarch "$stage/backend" /etc/config/forkop \
    'ca-bundle ip kmod-nft-nat kmod-nft-tproxy libc nftables uclient-fetch ucode ucode-mod-fs ucode-mod-resolv ucode-mod-socket ucode-mod-ubus ucode-mod-uci ucode-mod-uloop sing-box-forkop=1.14.4-r1' \
    -s "post-install:$stage/scripts/backend-post" -s "post-upgrade:$stage/scripts/backend-post" \
    -s "pre-upgrade:$stage/scripts/backend-upgrade" -s "pre-deinstall:$stage/scripts/backend-remove"
package luci-app-forkop 2.0.0-r1 noarch "$stage/app" '' 'libc luci-base forkop=2.0.0-r1' \
    -s "post-install:$stage/scripts/app-post" -s "post-upgrade:$stage/scripts/app-post" \
    -s "pre-deinstall:$stage/scripts/app-pre"
package forkop-warp-recovery 0.1.0-r1 "$arch" "$stage/daemon" /etc/config/forkop_warp_recovery \
    'forkop=2.0.0-r1 ca-bundle curl ucode ucode-mod-fs ucode-mod-uci' \
    -s "post-install:$stage/scripts/daemon-post" -s "post-upgrade:$stage/scripts/daemon-post" \
    -s "pre-upgrade:$stage/scripts/daemon-upgrade" -s "pre-deinstall:$stage/scripts/daemon-remove"
package luci-app-forkop-warp-recovery 0.1.0-r1 noarch "$stage/widgets" '' \
    'luci-app-forkop=2.0.0-r1 forkop-warp-recovery=0.1.0-r1 rpcd' \
    -s "post-install:$stage/scripts/rpc-post" -s "post-upgrade:$stage/scripts/rpc-post" \
    -s "post-deinstall:$stage/scripts/rpc-post"
cp "$stage/keys/forkop-warp-recovery.pem" "$out/"
(cd "$out" && sha256sum ./*.apk forkop-warp-recovery.pem > SHA256SUMS)
