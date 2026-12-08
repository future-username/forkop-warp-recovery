include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-forkop-warp-recovery
PKG_VERSION:=0.1.0
PKG_RELEASE:=1
PKG_LICENSE:=GPL-2.0-or-later

include $(INCLUDE_DIR)/package.mk

define Package/luci-app-forkop-warp-recovery
  SECTION:=luci
  CATEGORY:=LuCI
  SUBMENU:=3. Applications
  TITLE:=Forkop WARP recovery widgets
  DEPENDS:=+luci-app-forkop +forkop-warp-recovery +rpcd
  PKGARCH:=all
endef

define Build/Configure
endef

define Build/Compile
endef

define Package/luci-app-forkop-warp-recovery/install
	$(INSTALL_DIR) $(1)/www/luci-static/resources/forkop
	$(INSTALL_DIR) $(1)/usr/libexec/rpcd $(1)/usr/share/rpcd/acl.d
	$(INSTALL_DATA) ./htdocs/luci-static/resources/forkop/warp-recovery.js $(1)/www/luci-static/resources/forkop/
	$(INSTALL_BIN) ./root/usr/libexec/rpcd/forkop-warp-recovery $(1)/usr/libexec/rpcd/
	$(INSTALL_DATA) ./root/usr/share/rpcd/acl.d/luci-app-forkop-warp-recovery.json $(1)/usr/share/rpcd/acl.d/
endef

$(eval $(call BuildPackage,luci-app-forkop-warp-recovery))
