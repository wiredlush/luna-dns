FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend
WORKDIR /luna-dns/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.25 AS go-builder
WORKDIR /luna-dns
COPY . .
ENV CGO_ENABLED=0
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT

FROM go-builder AS cli-builder
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" GOARM="${TARGETVARIANT#v}" make cli

FROM go-builder AS web-builder
COPY --from=frontend /luna-dns/pkg/web/static/ ./pkg/web/static/
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" GOARM="${TARGETVARIANT#v}" \
    go build -trimpath -ldflags="-w -s" -tags web -o build/luna-dns ./cmd/luna-dns

FROM alpine:3.17 AS cli
WORKDIR /etc/luna-dns
COPY config.yml .
COPY --from=cli-builder /luna-dns/build/luna-dns-cli /usr/bin/
ENTRYPOINT ["/usr/bin/luna-dns-cli"]
CMD ["/etc/luna-dns/config.yml"]

FROM alpine:3.17 AS web
COPY --from=web-builder /luna-dns/build/luna-dns /usr/bin/
WORKDIR /var/lib/luna-dns
VOLUME ["/var/lib/luna-dns"]
EXPOSE 8080/tcp
ENTRYPOINT ["/usr/bin/luna-dns"]
CMD ["-web-addr", ":8080", "-db", "/var/lib/luna-dns/luna-dns.db"]
