# linchange appliance ISO

A Debian-based appliance image that ships the `linchange` package and installs
it together with a first-boot configuration wizard.

The appliance does **not** duplicate the linchange setup logic. It reuses
`linchange setup` (the TUI wizard in `internal/setup` and `internal/tui`) so
the same defaults, the same validation and the same secret generation apply on
a normal Debian install and on an appliance.

## What the image contains

- Debian 13 (trixie), amd64, hybrid BIOS/UEFI ISO.
- `linchange` installed from a local `.deb` (the package built from this
  repository).
- PostgreSQL, OpenSSH, CA certificates, console tools.
- Calamares + a minimal X server for the Debian installer.
- A console menu on the live image: install to disk, root shell, reboot.
- A first-boot service on tty1 that:
  - waits for the network;
  - ensures PostgreSQL is running and creates a `linchange` role/database with
    a random password;
  - runs the existing `linchange setup` wizard, which asks for the hostname,
    mail domain, TLS mode (including Let's Encrypt/ACME), protocols and the
    first administrator;
  - generates the JWT, TOTP and DKIM encryption keys with the system CSPRNG;
  - validates the configuration with the same loader the service uses;
  - fixes the file ownership (`root:linchange`, `0640`) so the service user can
    read it while keeping it out of world reach;
  - enables and starts `linchange`.
- A GRUB theme used by the ISO and installed on the target by Calamares
  (`/boot/grub/themes/linchange`, `/etc/default/grub.d/99-linchange-theme.cfg`).
- A default partition layout with **root last**: `[EFI] swap root (100%)`.
  That makes growing a VM disk a single `linchange-grow-root` command.

## Default partition layout

Calamares' "Erase disk" default is configured in
`config/includes.chroot/etc/calamares/modules/partition.conf`:

```text
[EFI system partition, prepended automatically on UEFI]
swap            2 GiB
/               100% of the remaining space   <-- last partition
```

Root is last on purpose. To grow a VM:

1. Power off the VM and enlarge its virtual disk in the hypervisor.
2. Boot the appliance and run:

   ```bash
   sudo linchange-grow-root
   ```

The helper runs `growpart` on the root partition (the last one) and then
`resize2fs` (or `xfs_growfs`/`btrfs`). It refuses to guess when root is on LVM
or another indirection. The same layout can be changed for a larger swap or a
separate `/boot` by editing `partition.conf` and rebuilding the ISO.


## Requirements

Host for building:

- Docker (the build runs `live-build` in a privileged Debian trixie container).
- About 10 GiB free disk space while building.
- The linchange `.deb` in `../dist/` or a working `../package-docker.sh`.

On the appliance, for Let's Encrypt:

- a public A/AAAA record for the chosen hostname pointing at the machine;
- TCP 80 and 443 reachable from the internet;
- an MX record for the mail domain pointing at the hostname;
- outbound SMTP (port 25) if the appliance must deliver mail directly.

The first-boot wizard explains these before the TLS question, and the existing
wizard warns when the hostname is `localhost`. A configuration with TLS
disabled is still possible for a test machine.

## Build

```bash
cd appliance
./build.sh                    # newest ../dist/linchange_*.deb, or builds one
./build.sh --deb /path/to/linchange_x.y.z_amd64.deb
make iso                      # same as ./build.sh
```

Output:

```text
appliance/out/linchange-appliance_<version>_amd64.iso
appliance/out/linchange-appliance_<version>_amd64.iso.sha256
```

`build.sh` builds the builder image on first use. `--no-cache` rebuilds it.
The build is intentionally a privileged container because `live-build` needs
to mount proc/sys and chroot; nothing runs privileged on the host.

## Boot and install

Boot the ISO in a VM or from a USB stick. On the live console:

1. **Install Debian + linchange to disk** starts Calamares. Choose the disk,
   the user account and the hostname. Calamares unpacks the live system,
   installs GRUB with the linchange theme, and removes the installer packages
   from the target.
2. Reboot into the installed system. On the first boot, tty1 shows the
   linchange first-boot wizard after the network is up.
3. Answer the wizard. When it finishes, the server starts and prints the web
   interface URL, the configuration path and the log command.

The live menu also offers a root shell and a reboot, so a machine with no
working graphics can still be inspected and the installer started manually.

## First boot and reconfiguration

The first-boot service only runs while `/etc/linchange/linchange.yaml` does not
exist. Afterwards:

```bash
sudo linchange-appliance configure   # re-run the linchange setup wizard
sudo linchange-appliance status      # config + service state
sudo linchange-appliance logs        # journalctl -u linchange -f
```

`linchange-appliance configure` reuses the same wizard with the existing
configuration pre-filled and the database password from
`/etc/linchange/.db-password` (root-only). It is the supported way to change the
hostname, domain, TLS or administrator on the appliance.

The database password is generated on first boot and written to
`/etc/linchange/.db-password` (0600 root). It is also written into the linchange
configuration, which is `root:linchange` `0640` so the service can read it.
Back up both the configuration and the PostgreSQL database before reinstalling.

## Let's Encrypt

Choosing **Automatic, from Let's Encrypt (ACME)** in the wizard enables:

- ACME HTTP-01 on port 80;
- HTTPS on 443 (the wizard asks whether to serve HTTPS directly);
- automatic renewal by the linchange ACME manager.

The certificate is requested on the first start of `linchange`, after the
wizard exits. If DNS or the firewall were not ready, the service stays up and
retries; watch it with:

```bash
sudo journalctl -u linchange -f
```

then re-run `sudo linchange-appliance configure` (or restart the service) once
the records and ports are correct.

## GRUB theme

- ISO: `config/includes.binary/boot/grub/themes/linchange/` plus
  `config/bootloaders/grub-pc/grub.cfg`.
- Installed system: `config/includes.chroot/usr/share/grub/themes/linchange/`,
  copied to `/boot/grub/themes/linchange` by
  `hooks/0200-grub-theme.hook.chroot`, and selected by
  `/etc/default/grub.d/99-linchange-theme.cfg`.
- Artwork is in `art/` and can be regenerated with ImageMagick; the committed
  PNGs are what the build uses, so the container does not need image tools.

After changing the theme files, rebuild the ISO. On an installed machine,
`sudo update-grub` after replacing the files under `/boot/grub/themes/linchange`.

## Testing

```bash
make check                 # shell syntax checks
make run                   # QEMU with KVM, GUI display, 4 GiB RAM
DISPLAY_MODE=none make run # headless; use the serial console
```

The QEMU helper creates `out/appliance-test.qcow2` if missing, forwards host
ports 18080/18443 to the guest's 80/443, and boots the newest ISO. Calamares is
graphical; the first-boot wizard is on tty1 after installation.

## Layout

```text
appliance/
  build.sh                     host entry point; runs live-build in Docker
  Dockerfile.builder           privileged builder image
  config/package-lists/        live packages (incl. linchange)
  config/packages.chroot/      the selected .deb is copied here by build.sh
  config/bootloaders/          ISO GRUB menu with the linchange theme
  hooks/                       chroot setup: services, theme, Calamares branding
  config/includes.chroot/      firstboot, live menu, GRUB theme, branding, units
  config/includes.chroot/etc/calamares/modules/partition.conf
                               [EFI] swap root (root last, easy to grow)
  config/includes.chroot/usr/local/bin/linchange-grow-root
                               grow the last partition after a VM disk resize
  config/includes.binary/      ISO boot theme
  art/                         GRUB and Calamares artwork
  test/qemu.sh                 local VM smoke test
```

## Notes and limitations

- The appliance is amd64 only in this first cut. The same config can build
  arm64 with `--architecture arm64` once the bootloader set is adjusted.
- Secure Boot: the package list includes `shim-signed` and
  `grub-efi-amd64-signed`; Calamares uses the signed EFI loader when present.
  Test on the target firmware before shipping.
- Calamares is a graphical installer. On a serial-only machine, use the live
  menu's root shell and run `/usr/bin/calamares` manually only if a display is
  available; otherwise install Debian normally into the same disk layout and
  then install the built `.deb` plus the files under `config/includes.chroot`.
- The linchange package's own `postinst` does not configure the server; the
  first-boot service is what turns a fresh install into a configured appliance.
- The image pins the linchange version from the `.deb` filename. Rebuild the
  ISO after every new package build if you want the appliance to carry it.
