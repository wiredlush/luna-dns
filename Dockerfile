FROM --platform=$BUILDPLATFORM golang:1.25 AS builder
WORKDIR /luna-dns
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY pkg/ ./pkg/
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" GOARM="${TARGETVARIANT#v}" \
    go build -trimpath -ldflags="-w -s" -o /luna-dns/build/luna-dns ./cmd/luna-dns

FROM alpine:3.23
COPY --from=builder /luna-dns/build/luna-dns /usr/bin/
WORKDIR /var/lib/luna-dns
VOLUME ["/var/lib/luna-dns"]
EXPOSE 8080/tcp 53/udp 53/tcp
ENTRYPOINT ["/usr/bin/luna-dns", "-db", "/var/lib/luna-dns/luna-dns.db"]
