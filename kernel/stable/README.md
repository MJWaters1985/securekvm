# Upstream stable fixes on Rockchip's kernel

Rockchip's `develop-6.1` (pinned in `sources.lock`) stops at Linux 6.1.172.
`linux-6.1.196-on-rockchip-77168c8.patch.xz` brings it to 6.1.196: it is
the difference between the pinned Rockchip commit and merges of the
upstream stable tags `v6.1.194`, `v6.1.195`, then `v6.1.196`, into it. `kernel-prepare.sh` checks it
against `SHA256SUMS` and applies it before SecureKVM's own patches.

## Reproducing it

```sh
git init k && cd k
git fetch --shallow-since=2026-05-01 https://github.com/rockchip-linux/kernel 77168c8d5ab82399f65a80e9f807b50ba37cf483
git tag rk FETCH_HEAD
git fetch --shallow-since=2026-05-01 https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git tag v6.1.194
git checkout -b merge rk && git merge v6.1.194     # merge base: v6.1.172
# resolve as below, commit, then:
git fetch --shallow-exclude=v6.1.193 https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git tag v6.1.195
git merge v6.1.195
# resolve as in "Merging v6.1.195", commit, then:
git fetch --shallow-exclude=v6.1.194 https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git tag v6.1.196
git merge v6.1.196
# resolve as in "Merging v6.1.196", commit, then:
git diff rk HEAD | xz -9e > linux-6.1.196-on-rockchip-77168c8.patch.xz
```

## Conflict resolutions (38 files, merging v6.1.194)

Files our kernels don't build: Rockchip's version kept. Device trees of
other SoCs (rk3328, rk3566, rk3568, rk356x-base), camera sensors (ov08d10,
ov5648, ov8856, ov8865), analogix DP, dw_hdmi-rockchip, VOP2, pwm-fan,
sdhci-of-dwcmshc, mtdcore, pcie-rockchip-host, phy-rockchip-snps-pcie3,
rtc-s35390a, u_audio.

Files we build, merged by hand:

| File | Resolution |
| --- | --- |
| `include/linux/usb/quirks.h` | both quirks kept; Rockchip uses BIT(19) for `USB_QUIRK_AUTO_SUSPEND`, so upstream's `USB_QUIRK_WINDOWS_CONFIG_REQ_SIZE` moves to BIT(20) |
| `drivers/usb/core/quirks.c` | both table entries, in vendor-ID order |
| `drivers/usb/dwc3/core.h`, `core.c` | Rockchip's 50 ISOC retries and `dwc3_get_clocks()`, plus upstream's `DWC3_ERR_RECOVERY_MAX` and vbus-draw work |
| `drivers/net/ethernet/stmicro/stmmac/common.h` | upstream's `STMMAC_NEXT_ENTRY` rename, with `STMMAC_GET_ENTRY` kept as an alias for Rockchip's code |
| `drivers/net/ethernet/stmicro/stmmac/dwmac-rk.c` | Rockchip's clock enabling (it never returns early, so upstream's leak fix doesn't apply) |
| `sound/core/info.c` | upstream's (it uses `guard(mutex)`; an explicit unlock would unlock twice) |
| `sound/soc/rockchip/rockchip_pdm.c` | Rockchip's resume path |
| `drivers/soc/rockchip/pm_domains.c` | Rockchip's parent/child idle logic plus upstream's error check on `rockchip_pm_add_subdomain()` |
| `drivers/i2c/i2c-core-base.c` | both forward declarations |
| `drivers/media/usb/uvc/uvc_driver.c` | upstream's (no autosuspend by default) |
| `arch/arm64/Kconfig`, `kernel/cpu_errata.c` | upstream's erratum 4118414 (CVE-2025-10263) list, a superset of Rockchip's backport, and erratum 4193714 |
| `drivers/dma-buf/dma-heap.c` | upstream's allocate path (fd published only after `copy_to_user()` succeeds); Rockchip's exported `dma_heap_find()` and `dma_heap_buffer_alloc()` kept; Rockchip's `GET_PHYS` ioctl copies its result out itself, as the shared copy moved into the ALLOC case |
| `mm/page_alloc.c`, `mm/internal.h`, `mm/mm_init.c` | upstream moved memmap init to `mm_init.c` (a dependency of a ZONE_DEVICE fix); `__init_single_page()` is non-static as upstream needs, with Rockchip's extra `zero_page_struct` argument (`true` for the moved caller, as Rockchip passed) |

Rockchip's whole file kept (upstream changes in these are left out):

| File | Upstream changes left out | Why |
| --- | --- | --- |
| `drivers/gpio/gpio-rockchip.c` | devm clock conversion; of 6.1.194's debounce fix (13467fd6998f) only the divider underflow guard is taken, as Rockchip already rejects a zero clock rate and `unsigned long` is 64-bit here | cleanup only; Rockchip handles the v2 and newer GPIO blocks differently |
| `drivers/nvmem/rockchip-otp.c` | refactor, "serialize reads" | Rockchip's driver differs; OTP is read at boot only |
| `drivers/iommu/rockchip-iommu.c` | two RV1126 IOMMU fixes | upstreamed BSP fixes Rockchip's tree handles its own way; the tested encoder path |
| `drivers/irqchip/irq-gic-v3-its.c` | 15 fixes | the RV1126B has no ITS |
| `drivers/spi/spi-rockchip.c` | out-of-bounds and ISR fixes | neither board enables SPI |

## Merging v6.1.195 (2 files)

| File | Resolution |
| --- | --- |
| `drivers/usb/host/xhci.c` | upstream's fix (free the slot by the local `slot_id`, as `udev->slot_id` is not set yet when allocation fails), applied to Rockchip's combined `xhci_disable_and_free_slot()` call |
| `sound/soc/rockchip/Kconfig` | SPDIF selects both Rockchip's `SND_PCM_IEC958` and upstream's `REGMAP_MMIO` |

## Merging v6.1.196 (1 file)

| File | Resolution |
| --- | --- |
| `drivers/usb/core/quirks.c` | both table entries, in vendor-ID order: Rockchip's (Lexar Flash) and upstream's (Mobapad C2 Lite) |
