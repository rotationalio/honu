# Dynamic Builds
ARG BUILDER_IMAGE=golang:1.27-bookworm
ARG FINAL_IMAGE=debian:bookworm-slim

# Build stage
FROM --platform=${BUILDPLATFORM} ${BUILDER_IMAGE} AS builder

# Build Args
ARG GIT_REVISION=""
ARG BUILD_DATE=""

# Platform args
ARG TARGETOS
ARG TARGETARCH
ARG TARGETPLATFORM

# Ensure ca-certificates are up to date
RUN update-ca-certificates

# Use modules for dependencies
WORKDIR $GOPATH/src/go.rtnl.ai/honu

COPY go.mod .
COPY go.sum .

ENV CGO_ENABLED=0
ENV GO111MODULE=on
RUN go mod download
RUN go mod verify

# Copy package
COPY pkg/ pkg/
COPY cmd/ cmd/

# Build binary
# The build date is today unless the BUILD_DATE build arg is set
RUN BUILD_DATE="${BUILD_DATE:-$(date +%Y-%m-%d)}" && \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -ldflags="-X 'go.rtnl.ai/honu/pkg.GitVersion=${GIT_REVISION}' -X 'go.rtnl.ai/honu/pkg.BuildDate=${BUILD_DATE}'" \
    -o /go/bin/honudb \
    ./cmd/honudb

# Final Stage
FROM ${FINAL_IMAGE} AS final

LABEL maintainer="Rotational Labs <support@rotational.io>"
LABEL description="Honu distributed database replica instance"

# Ensure ca-certificates are up to date
RUN set -x && apt-get update && \
    DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates && \
    rm -rf /var/lib/apt/lists/*

# Copy the binary to the production image from the builder stage
COPY --from=builder /go/bin/honudb /usr/local/bin/honudb

EXPOSE 3264

CMD [ "/usr/local/bin/honudb", "serve" ]
