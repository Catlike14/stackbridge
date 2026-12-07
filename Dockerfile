# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/stackbridge ./cmd/stackbridge

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/stackbridge /stackbridge
# /data must be writable by the nonroot user (uid 65532).
COPY --from=build --chown=65532:65532 /tmp /data
ENV STACKBRIDGE_DB=/data/stackbridge.db STACKBRIDGE_ADDR=:8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/stackbridge", "healthcheck"]
ENTRYPOINT ["/stackbridge"]
