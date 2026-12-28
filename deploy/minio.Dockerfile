# 构建目录由 make minio-image 准备
FROM scratch
ARG VERSION
LABEL org.opencontainers.image.source="https://github.com/minio/minio" \
      org.opencontainers.image.version=$VERSION
COPY --chown=65532:65532 rootfs/ /
COPY minio /minio
ENV HOME=/home/minio
USER 65532:65532
ENTRYPOINT ["/minio"]
CMD ["server", "/data", "--console-address", ":9001"]
