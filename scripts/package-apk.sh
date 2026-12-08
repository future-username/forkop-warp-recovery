#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
set -eu

if [ "$#" -ne 5 ]; then
    echo "Usage: $0 SDK_APK APK_ARCH BINARY SIGNING_KEY OUTPUT_DIR" >&2
    exit 2
fi

apk=$1
arch=$2
binary=$3
key=$4
out=$5
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
mkdir -p "$out" "$stage/daemon" "$stage/widgets" "$stage/scripts" "$stage/keys"

[ "$(id -u)" -eq 0 ] || { echo "Run inside fakeroot, unshare -r, or a build container" >&2; exit 1; }
openssl pkey -in "$key" -pubout -out "$stage/keys/forkop-warp-recovery.pem"

cp -R "$root/forkop-warp-recovery/files/." "$stage/daemon/"
mkdir -p "$stage/daemon/usr/sbin"
cp "$binary" "$stage/daemon/usr/sbin/forkop-warp-recovery"
mkdir -p "$stage/widgets/www"
cp -R "$root/luci-app-forkop-warp-recovery/htdocs/." "$stage/widgets/www/"
cp -R "$root/luci-app-forkop-warp-recovery/root/." "$stage/widgets/"

find "$stage/daemon" "$stage/widgets" -type d -exec chmod 0755 {} +
find "$stage/daemon" "$stage/widgets" -type f -exec chmod 0644 {} +
chmod 0755 "$stage/daemon/etc/init.d/forkop-warp-recovery" "$stage/daemon/usr/sbin/forkop-warp-recovery"
chmod 0755 "$stage/widgets/usr/libexec/rpcd/forkop-warp-recovery"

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
rm -f /tmp/luci-indexcache /tmp/luci-indexcache.*
/etc/init.d/rpcd reload || /etc/init.d/rpcd restart
EOF
for side in upgrade remove; do
    printf "#!/bin/sh\nexec /bin/sh -s %s <<'FORKOP_SCRIPT'\n" "$side" > "$stage/scripts/daemon-$side"
    cat "$stage/scripts/daemon-pre" >> "$stage/scripts/daemon-$side"
    printf 'FORKOP_SCRIPT\n' >> "$stage/scripts/daemon-$side"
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

package forkop-warp-recovery 0.1.1-r1 "$arch" "$stage/daemon" /etc/config/forkop_warp_recovery \
    'forkop ca-bundle ucode ucode-mod-fs ucode-mod-uci' \
    -s "post-install:$stage/scripts/daemon-post" -s "post-upgrade:$stage/scripts/daemon-post" \
    -s "pre-upgrade:$stage/scripts/daemon-upgrade" -s "pre-deinstall:$stage/scripts/daemon-remove"
package luci-app-forkop-warp-recovery 0.1.1-r1 noarch "$stage/widgets" '' \
    'luci-app-forkop forkop-warp-recovery=0.1.1-r1 rpcd' \
    -s "post-install:$stage/scripts/rpc-post" -s "post-upgrade:$stage/scripts/rpc-post" \
    -s "post-deinstall:$stage/scripts/rpc-post"
cp "$stage/keys/forkop-warp-recovery.pem" "$out/"
(cd "$out" && sha256sum ./*.apk forkop-warp-recovery.pem > SHA256SUMS)
