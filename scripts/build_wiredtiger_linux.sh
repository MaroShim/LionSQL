#!/usr/bin/env bash
# ==============================================================================
# scripts/build_wiredtiger_linux.sh
# Hermetic Docker builder for WiredTiger 11.x static library targeting Linux
# (amd64 and arm64) with zero external compression .so dependencies.
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
WT_VERSION="${1:-11.3.1}"
ARCH_TARGET="${2:-all}" # amd64, arm64, or all

build_arch() {
    local go_arch="$1"
    local docker_platform="$2"
    local wt_arch="$3"
    local dest_dir="${ROOT_DIR}/pkg/storage/wiredtiger/lib/linux_${go_arch}"

    mkdir -p "${dest_dir}/include"
    echo "=== Building WiredTiger v${WT_VERSION} for Linux (${go_arch}) via Docker (${docker_platform}) ==="

    docker run --platform "${docker_platform}" --rm \
        -v "${dest_dir}:/out" \
        ubuntu:22.04 bash -c "
            set -euo pipefail
            export DEBIAN_FRONTEND=noninteractive
            apt-get update -qq && apt-get install -y -qq --no-install-recommends \
                git ca-certificates cmake ninja-build build-essential python3

            git clone --depth 1 --branch '${WT_VERSION}' https://github.com/wiredtiger/wiredtiger.git /tmp/wt
            cd /tmp/wt

            # Skip Python Development component search (not needed for static C library)
            sed -i 's/source_python3_package.*/set(python_version "3.10")/' cmake/configs/base.cmake
            # Exclude non-library subdirectories (benchmarks, examples, tests, tools)
            sed -i 's/add_subdirectory(bench/# add_sub/g' CMakeLists.txt
            sed -i 's/add_subdirectory(examples)/# add_sub/g' CMakeLists.txt
            sed -i 's/add_subdirectory(test)/# add_sub/g' CMakeLists.txt
            sed -i 's/add_subdirectory(tools/# add_sub/g' CMakeLists.txt

            mkdir build && cd build
            cmake .. -G Ninja \
                -DWT_ARCH=${wt_arch} \
                -DWT_OS=linux \
                -DCMAKE_BUILD_TYPE=Release \
                -DENABLE_STATIC=1 \
                -DENABLE_SHARED=0 \
                -DHAVE_ATTACH=0 \
                -DENABLE_SNAPPY=0 \
                -DENABLE_LZ4=0 \
                -DENABLE_ZLIB=0 \
                -DENABLE_ZSTD=0 \
                -DENABLE_PYTHON=0

            ninja wiredtiger_static

            find . -name 'libwiredtiger*.a' -exec cp -v {} /out/libwiredtiger.a \;
            find /tmp/wt -name 'wiredtiger.h' -exec cp -v {} /out/include/ \;
            find /tmp/wt -name 'wiredtiger_ext.h' -exec cp -v {} /out/include/ \; 2>/dev/null || true

            ls -lh /out/libwiredtiger.a /out/include/
        "
}

case "${ARCH_TARGET}" in
    amd64)
        build_arch "amd64" "linux/amd64" "x86"
        ;;
    arm64)
        build_arch "arm64" "linux/arm64" "aarch64"
        ;;
    all)
        build_arch "amd64" "linux/amd64" "x86"
        build_arch "arm64" "linux/arm64" "aarch64"
        ;;
    *)
        echo "Usage: $0 [WT_VERSION] [amd64|arm64|all]" >&2
        exit 1
        ;;
esac

echo "=== Linux WiredTiger v${WT_VERSION} static bundle ready ==="
