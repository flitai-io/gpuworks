#!/usr/bin/env bash
# Run on Linux/amd64 with CUDA 12.8. Use a new directory outside the checkout.
set -euo pipefail
umask 022
if [[ $# -lt 1 || $# -gt 2 || ( -n ${2:-} && ${2:-} != --verify-source ) ]]; then
    echo "Usage: bash build-runtime.sh NEW_OUTPUT_DIR [--verify-source]" >&2
    exit 2
fi
recipe=$(cd -- "$(dirname -- "$0")" && pwd)
mkdir -- "$1"
cd -- "$1"
out=$PWD
archive=b13559.tar.gz
if [[ -n ${LLAMA_TARBALL:-} ]]; then
    cp -- "$LLAMA_TARBALL" "$archive"
else
    curl --fail --location --proto '=https' --retry 3 \
        "https://codeload.github.com/ggml-org/llama.cpp/tar.gz/refs/tags/b13559" -o "$archive"
fi
printf '%s  %s\n' ec0c7b0c596143c8f2d897602a6666e67e99eeaafaa0e10181e3662d0b69ff8d "$archive" | sha256sum -c -
tar --no-same-owner -xzf "$archive"
src=$out/llama.cpp-b13559
(
    cd "$src"
    export GIT_CEILING_DIRECTORIES=$out
    git -c core.autocrlf=false apply --check "$recipe/hy41-fast4.patch"
    git -c core.autocrlf=false apply "$recipe/hy41-fast4.patch"
    sha256sum -c "$recipe/source-sha256.txt"
)
if [[ ${2:-} == --verify-source ]]; then
    exit 0
fi

cmake -S "$src" -B build -G Ninja \
    -DGGML_CUDA=ON -DCMAKE_CUDA_ARCHITECTURES=89 -DGGML_CUDA_NCCL=OFF \
    -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=ON -DGGML_NATIVE=OFF -DGGML_CCACHE=OFF \
    -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_SERVER=ON \
    -DLLAMA_BUILD_TOOLS=ON -DGGML_CUDA_GRAPHS=ON -DGGML_BACKEND_DL=OFF \
    -DLLAMA_BUILD_UI=OFF -DLLAMA_BUILD_NUMBER=13559 -DLLAMA_BUILD_COMMIT=6a72ead81 \
    -DCMAKE_BUILD_WITH_INSTALL_RPATH=ON -DCMAKE_INSTALL_RPATH='$ORIGIN' \
    -DCMAKE_SHARED_LINKER_FLAGS='-Wl,--disable-new-dtags' -DCMAKE_EXE_LINKER_FLAGS='-Wl,--disable-new-dtags'
cmake --build build --target llama-server -j "${JOBS:-8}"

# These are operator equivalence tests, not performance benchmarks.
for name in pool4 mask; do
    "${CXX:-c++}" -std=c++17 -O2 -I "$src/ggml/include" "$src/tests/test-hy41-$name.cpp" \
        -L build/bin -lggml-cuda -lggml-cpu -lggml-base -lggml -o "check-$name"
    LD_LIBRARY_PATH="$out/build/bin:${LD_LIBRARY_PATH:-}" "./check-$name" | tee "check-$name.log"
done
test "$(grep -c 'CUDA.*max_abs=0 unequal=0' check-pool4.log)" -eq 10
test "$(grep -c 'diff_bytes=0' check-mask.log)" -eq 64

runtime=$out/hy41-fast4
mkdir "$runtime"
install -m 0644 "$src/LICENSE" "$runtime/"
for file in llama-server libllama-server-impl.so libllama-common.so.1 libmtmd.so.1 libggml.so.1 \
            libggml-base.so.1 libggml-cpu.so.1 libggml-cuda.so.1 libllama.so.1; do
    install -m 0755 "build/bin/$file" "$runtime/"
done
readelf -d "$runtime/llama-server" | grep 'RPATH.*ORIGIN'
ldd "$runtime/llama-server" > dependencies.txt
if grep -E 'not found|libcudart\.so\.13|libcublas.*so\.13' dependencies.txt; then
    echo 'Expected a CUDA 12.x runtime with no missing dependencies' >&2
    exit 1
fi
"$runtime/llama-server" --version
# Pin the trusted build inside the template. Never trust a checksum supplied by a model repository.
(cd "$runtime" && LC_ALL=C sha256sum LICENSE llama-server lib*.so* > SHA256SUMS)
digest=$(sha256sum "$runtime/SHA256SUMS")
sed "s/__FAST4_SHA256__/${digest%% *}/" "$recipe/fast4.yaml" > fast4.yaml
printf 'Install %s with the weights and import %s/fast4.yaml\n' "$runtime" "$out"
