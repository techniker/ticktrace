# Pinned environment for the statistics oracle and golden-file generator.
# python:3.12.15-slim, manifest-list digest; image created 2026-10-21 (more
# than two weeks before 2026-11-24) and no longer rebuilt since 3.12.16.
ARG BASE_IMAGE=python:3.12.15-slim@sha256:a0f57064cbdcd6285fa45f51237ab0b35ea8ebaed06a1f5973e89e19dfb86704
FROM ${BASE_IMAGE}
ARG BASE_IMAGE

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONHASHSEED=0 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    STATS_ORACLE_BASE_IMAGE=${BASE_IMAGE} \
    # Byte-identical output on every x86-64 host (an emulated amd64 container
    # on Apple silicon offers AVX2 but no AVX-512; GitHub runners usually
    # offer AVX-512): numpy and OpenBLAS use the same AVX2 (x86-64-v3) code
    # paths everywhere, and one thread, so reductions keep one order.
    NPY_DISABLE_CPU_FEATURES="X86_V4 AVX512_ICL AVX512_SPR" \
    OPENBLAS_CORETYPE=Haswell \
    OPENBLAS_NUM_THREADS=1 \
    OMP_NUM_THREADS=1

COPY requirements.txt /tmp/requirements.txt
# allantools declares matplotlib, pytest, sphinx and others as install
# requirements; the oracle needs only numpy and scipy, so every package is
# installed from the pinned, hash-checked list with --no-deps and nothing floats.
RUN pip install --only-binary=:all: --no-deps --require-hashes -r /tmp/requirements.txt \
    && rm /tmp/requirements.txt
