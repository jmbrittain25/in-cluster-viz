# One image with all programs: viz (the tool), sim (everything around it) and
# fusion (what works beside a tracker).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# Behind a proxy with its own certificate: docker build --secret id=ca,src=ca.pem .
RUN --mount=type=secret,id=ca,target=/etc/ssl/certs/build-ca.pem --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd cmd
COPY internal internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/viz ./cmd/sim ./cmd/fusion

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/viz /out/sim /out/fusion /usr/local/bin/
USER 65532:65532
EXPOSE 8080
CMD ["viz", "serve"]
