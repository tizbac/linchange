SHELL := /bin/bash
ISO_DIR := out

.PHONY: all iso deb run clean clean-build check

all: iso

# Build the appliance ISO. build.sh selects the newest ../dist/linchange_*.deb
# or builds one with ../package-docker.sh when there is none.
iso:
	./build.sh

# Build only the linchange Debian package.
deb:
	( cd .. && ./package-docker.sh )

# Boot the newest ISO in QEMU with KVM. Set DISPLAY_MODE=gtk to see Calamares.
run:
	./test/qemu.sh

# Remove the generated ISO and the live-build work tree. The static config is
# kept; only generated directories are removed.
clean:
	rm -rf work chroot binary .build auto cache local $(ISO_DIR)

# Check the shell scripts and the static configuration without building.
check:
	bash -n build.sh test/qemu.sh
	bash -n config/includes.chroot/usr/lib/linchange/firstboot
	bash -n config/includes.chroot/usr/lib/linchange/live-menu
	bash -n config/includes.chroot/usr/local/bin/linchange-appliance
	bash -n config/includes.chroot/usr/local/bin/linchange-grow-root
	sh -n hooks/*.hook.chroot
	python3 -c 'import yaml; yaml.safe_load(open("config/includes.chroot/etc/calamares/modules/partition.conf"))'
	@echo "static checks ok"
