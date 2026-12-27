# SPDX-License-Identifier: Apache-2.0
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w -X main.Version=${VERSION}" -o /out/supply-depot ./cmd/supply-depot

FROM alpine:3.21
RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 -S supply-depot \
    && adduser -u 10001 -S -G supply-depot -H supply-depot \
    && install -d -o supply-depot -g supply-depot -m 0700 /data
COPY --from=build /out/supply-depot /usr/local/bin/supply-depot
USER 10001:10001
ENV SUPPLY_DEPOT_BIND=0.0.0.0 \
    SUPPLY_DEPOT_PORT=17300 \
    SUPPLY_DEPOT_DB=/data/supply-depot.db
VOLUME /data
EXPOSE 17300
HEALTHCHECK --interval=30s --timeout=5s \
    CMD wget -q -O /dev/null "http://127.0.0.1:${SUPPLY_DEPOT_PORT}/v1/health" || exit 1
ENTRYPOINT ["supply-depot"]
CMD ["daemon"]
