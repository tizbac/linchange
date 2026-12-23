FROM debian:trixie

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        live-build \
        debootstrap \
        xorriso \
        squashfs-tools \
        mtools \
        dosfstools \
        grub-pc-bin \
        grub-efi-amd64-bin \
        ca-certificates \
        curl \
        git \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src/appliance

ENTRYPOINT ["/bin/bash"]
