# Packs the Linux programs that scripts/build.sh left in dist/, so run that first.
FROM scratch AS release
ARG TARGETARCH
ADD dist/makegood_*_linux_${TARGETARCH}.tar.gz /

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=release /*/makegood /usr/local/bin/
COPY --from=release /*/LICENSE /*/THIRD_PARTY_LICENSES.txt /usr/share/doc/makegood/
WORKDIR /data
EXPOSE 7979
ENTRYPOINT ["makegood"]
CMD ["serve"]
