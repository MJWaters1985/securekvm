################################################################################
#
# aic8800-firmware
#
################################################################################

# linux-firmware 20261224
AIC8800_FIRMWARE_VERSION = 6569e83cfaab540272bc7ae4a28957a00e9f8d1a
AIC8800_FIRMWARE_SITE = https://gitlab.com/kernel-firmware/linux-firmware/-/raw/$(AIC8800_FIRMWARE_VERSION)/aic/aic8800d80
AIC8800_FIRMWARE_SOURCE = fmacfw_8800d80_u02.bin
AIC8800_FIRMWARE_EXTRA_DOWNLOADS = \
	aic_userconfig_8800d80.txt \
	https://gitlab.com/kernel-firmware/linux-firmware/-/raw/$(AIC8800_FIRMWARE_VERSION)/LICENSES/LICENSE.aic
AIC8800_FIRMWARE_LICENSE = AIC firmware licence (redistribution unchanged)
AIC8800_FIRMWARE_LICENSE_FILES = LICENSE.aic

define AIC8800_FIRMWARE_EXTRACT_CMDS
	cp $(addprefix $(AIC8800_FIRMWARE_DL_DIR)/,fmacfw_8800d80_u02.bin aic_userconfig_8800d80.txt LICENSE.aic) $(@D)/
endef

define AIC8800_FIRMWARE_INSTALL_TARGET_CMDS
	$(INSTALL) -D -m 0644 $(@D)/fmacfw_8800d80_u02.bin $(TARGET_DIR)/lib/firmware/aic/aic8800d80/fmacfw_8800d80_u02.bin
	$(INSTALL) -D -m 0644 $(@D)/aic_userconfig_8800d80.txt $(TARGET_DIR)/lib/firmware/aic/aic8800d80/aic_userconfig_8800d80.txt
endef

$(eval $(generic-package))
