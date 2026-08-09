# syntax=docker/dockerfile:1
FROM golang:1.25-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /workspace

RUN apk add --no-cache ca-certificates

COPY go.mod ./
RUN go mod download

COPY . .
RUN export BUILD_GOOS="${TARGETOS:-linux}" BUILD_GOARCH="${TARGETARCH:-$(go env GOARCH)}" && \
    CGO_ENABLED=0 GOOS="${BUILD_GOOS}" GOARCH="${BUILD_GOARCH}" \
    go build -o /out/gateway ./cmd/gateway

FROM alpine:3.21
RUN addgroup --system gateway && adduser --system --ingroup gateway gateway
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/gateway /usr/local/bin/gateway
USER gateway
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/gateway"]
