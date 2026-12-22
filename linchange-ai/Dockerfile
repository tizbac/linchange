# syntax=docker/dockerfile:1
#
# The linchange-ai package builder.
#
# Two artifacts come out of this image:
#
#   /backport/   the llama.cpp stack, built from the Debian sid source
#                packages against trixie — the packages linchange-ai depends
#                on (llama.cpp-tools carries the server, libllama1 and
#                libggml1 its libraries). sid has them; trixie does not, so
#                they are rebuilt here, from the very sources Debian ships.
#
#   /package.deb the linchange-ai package itself: the embeddinggemma model,
#                the systemd unit and the service account. It carries no
#                binaries — the server is the dependency above.
#
# The build is CPU-only on purpose: the embeddings service runs on whatever
# host linchange runs on, and trixie does not carry the newer shaderc and
# ROCm tools the sid packaging asks for the GPU backends. The build profiles
# drop those backends and their build dependencies; the CPU backend is the one
# the service needs.

ARG DEBIAN_IMAGE=debian:trixie
FROM ${DEBIAN_IMAGE} AS packager

# The sid sources, pinned: the packages linchange-ai runs, exactly as Debian
# ships them. Bump these when the backport should follow a newer sid.
ARG GGML_ORIG=ggml_1.3.0.orig.tar.gz
ARG GGML_DEBIAN=ggml_1.3.0-2.debian.tar.xz
ARG LLAMA_ORIG=llama.cpp_1.2.0+dfsg.orig.tar.xz
ARG LLAMA_DEBIAN=llama.cpp_1.2.0+dfsg-1.debian.tar.xz
ARG GGML_URL=http://deb.debian.org/debian/pool/main/g/ggml
ARG LLAMA_URL=http://deb.debian.org/debian/pool/main/l/llama.cpp

# The linchange version this package is cut at, and the architecture it is
# built for: the host script passes them, the way package-docker.sh does.
ARG VERSION=0.0.0
ARG ARCH=amd64

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential cmake debhelper devscripts fakeroot pkgconf \
      libssl-dev help2man po-debconf quilt ca-certificates curl xz-utils \
      dh-python dh-sequence-bash-completion \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
RUN mkdir -p /backport /package/DEBIAN

# --- the sid sources ----------------------------------------------------------
# One fetch per file, with the name given: curl -O with several URLs keeps only
# the first one on disk and answers the rest to stdout, and without -f a 404
# would arrive as a file named after an error page.
RUN set -eu; \
    curl -fsSL -o "${GGML_ORIG}" "${GGML_URL}/${GGML_ORIG}"; \
    curl -fsSL -o "${GGML_DEBIAN}" "${GGML_URL}/${GGML_DEBIAN}"; \
    curl -fsSL -o "${LLAMA_ORIG}" "${LLAMA_URL}/${LLAMA_ORIG}"; \
    curl -fsSL -o "${LLAMA_DEBIAN}" "${LLAMA_URL}/${LLAMA_DEBIAN}"

# --- ggml ----------------------------------------------------------------------
# CPU-only: the profiles drop the BLAS, Vulkan and HIP backends and the build
# dependencies trixie does not carry. Arch-only: the python bindings are not
# part of the service.
ENV DEB_BUILD_PROFILES="pkg.ggml.noblas pkg.ggml.novulkan pkg.ggml.nohip"
RUN set -eu; \
    tar -xzf "${GGML_ORIG}"; \
    tar -tzf "${GGML_ORIG}" > /tmp/ggml-list.txt; \
    mv "$(head -1 /tmp/ggml-list.txt | cut -d/ -f1)" ggml-build; \
    cp "${GGML_DEBIAN}" ggml-build/; \
    cd ggml-build && tar -xf "${GGML_DEBIAN}" && \
    dpkg-buildpackage -us -uc -B -rfakeroot > /tmp/ggml-build.log 2>&1 || \
      { tail -40 /tmp/ggml-build.log; exit 1; }; \
    cd /build && cp libggml*.deb /backport/; \
    dpkg -i libggml1_*.deb libggml-dev_*.deb

# --- llama.cpp -------------------------------------------------------------------
RUN set -eu; \
    tar -xf "${LLAMA_ORIG}"; \
    tar -tf "${LLAMA_ORIG}" > /tmp/llama-list.txt; \
    mv "$(head -1 /tmp/llama-list.txt | cut -d/ -f1)" llama-build; \
    cp "${LLAMA_DEBIAN}" llama-build/; \
    cd llama-build && tar -xf "${LLAMA_DEBIAN}" && \
    dpkg-buildpackage -us -uc -B -rfakeroot > /tmp/llama-build.log 2>&1 || \
      { tail -40 /tmp/llama-build.log; exit 1; }; \
    cd /build && cp *.deb /backport/ 2>/dev/null || true; \
    ls -la /backport/

# --- the linchange-ai package ----------------------------------------------------
# The model, the unit, the account and the scripts: everything the service is,
# except the server it runs, which the dependency brings.
COPY pkg/linchange-ai.service /package/usr/lib/systemd/system/linchange-ai.service
COPY pkg/linchange-ai.sysusers /package/usr/lib/sysusers.d/linchange-ai.conf
COPY pkg/postinst pkg/prerm pkg/postrm /package/DEBIAN/
COPY models/ /package/usr/share/linchange-ai/models/
COPY pkg/control /package/control.template

# The control file: this package's version, the architecture, and the llama.cpp
# version the dependency is written against — read from the built package, so
# the two can never drift apart. The version comes from the package itself, not
# the file name: the filename drops the epoch (1:1.2.0+dfsg-1), the dependency
# must carry it.
RUN set -eu; \
    llama_deb=$(ls /backport/llama.cpp-tools_*_${ARCH}.deb | head -1); \
    llama_ver=$(dpkg-deb -f "${llama_deb}" Version); \
    sed -e "s|@VERSION@|${VERSION}|" \
        -e "s|@ARCH@|${ARCH}|" \
        -e "s|@LLAMA_VERSION@|${llama_ver}|" \
        /package/control.template > /package/DEBIAN/control; \
    rm /package/control.template; \
    chmod 755 /package/DEBIAN/postinst /package/DEBIAN/prerm /package/DEBIAN/postrm; \
    cd /package && find usr -type f -exec md5sum {} + > DEBIAN/md5sums; \
    dpkg-deb --build --root-owner-group /package /package.deb; \
    dpkg-deb --info /package.deb