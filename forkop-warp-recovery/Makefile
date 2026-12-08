include $(TOPDIR)/rules.mk

PKG_NAME:=forkop-warp-recovery
PKG_VERSION:=0.1.0
PKG_RELEASE:=1
PKG_LICENSE:=GPL-2.0-or-later

include $(INCLUDE_DIR)/package.mk

define Package/forkop-warp-recovery
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Forkop WARP recovery service
  DEPENDS:=+forkop +curl +ca-bundle +ucode +ucode-mod-fs +ucode-mod-uci @(x86_64||aarch64||arm||mips||mipsel||mips64||mips64el||i386||riscv64||powerpc64)
endef

define Package/forkop-warp-recovery/conffiles
/etc/config/forkop_warp_recovery
endef

GO_ARCH_x86_64:=amd64
GO_ARCH_aarch64:=arm64
GO_ARCH_arm:=arm
GO_ARCH_mips:=mips
GO_ARCH_mipsel:=mipsle
GO_ARCH_mips64:=mips64
GO_ARCH_mips64el:=mips64le
GO_ARCH_i386:=386
GO_ARCH_riscv64:=riscv64
GO_ARCH_powerpc64:=ppc64
RECOVERY_GOCMD?=go
RECOVERY_GOARM?=5,softfloat

define Build/Prepare
	$(INSTALL_DIR) $(PKG_BUILD_DIR)
	$(CP) ./src/*.go $(PKG_BUILD_DIR)/
endef

define Build/Configure
endef

define Build/Compile
	cd $(PKG_BUILD_DIR) && GO111MODULE=off GOPROXY=off CGO_ENABLED=0 +		GOOS=linux GOARCH=$(GO_ARCH_$(ARCH)) GOARM=$(RECOVERY_GOARM) +		GOMIPS=softfloat GOMIPS64=softfloat +		$(RECOVERY_GOCMD) build -trimpath -buildvcs=false -ldflags="-s -w" -o forkop-warp-recovery .
endef

define Package/forkop-warp-recovery/install
	$(INSTALL_DIR) $(1)/usr/sbin $(1)/etc/init.d $(1)/etc/config $(1)/lib/upgrade/keep.d
	$(INSTALL_DIR) $(1)/usr/share/forkop-warp-recovery
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/forkop-warp-recovery $(1)/usr/sbin/
	$(INSTALL_BIN) ./files/etc/init.d/forkop-warp-recovery $(1)/etc/init.d/
	$(INSTALL_CONF) ./files/etc/config/forkop_warp_recovery $(1)/etc/config/
	$(INSTALL_DATA) ./files/lib/upgrade/keep.d/forkop-warp-recovery $(1)/lib/upgrade/keep.d/
	$(INSTALL_DATA) ./files/usr/share/forkop-warp-recovery/*.uc $(1)/usr/share/forkop-warp-recovery/
endef

$(eval $(call BuildPackage,forkop-warp-recovery))
