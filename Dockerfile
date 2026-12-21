# syntax=docker/dockerfile:1

# Stampr API image: static Go binary on distroless, running as non-root.
#
#   docker build -t stampr-api:p0 .
#   docker run --rm -p 8080:8080 --env-file .env stampr-api:p0
#
# GO_VERSION must match the toolchain line in go.mod.
ARG GO_VERSION=1.27.5

FROM golang:${GO_VERSION} AS build
WORKDIR /src
# Never download a different toolchain inside the build.
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
ARG RELEASE=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags "-s -w -X main.release=${RELEASE}" -o /out/api ./cmd/api

# static-debian12 has CA certificates and tzdata, no shell or package manager.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/api"]
