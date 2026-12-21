# 1.27.5 trixie
FROM golang@sha256:187ee4553ae5186379f8d809ee20c9d2936de4d3054a5deedc189ec6128be5f2  AS builder

ARG VERSION
ENV PKG=github.com/DavidHernandez21/kubernetes-event-exporter/pkg

COPY . /app
WORKDIR /app
RUN CGO_ENABLED=0 GOOS=linux GO11MODULE=on go build -pgo=/app/default.pgo -ldflags="-s -w -X ${PKG}/version.Version=${VERSION}" -a -o /main .

# nonroot
FROM gcr.io/distroless/static@sha256:e2e927ec666bae08560abb3c55d0659eceabb657f56b6782ab500a9fc7f555e3
COPY --from=builder --chown=nonroot:nonroot /main /kubernetes-event-exporter

# https://github.com/GoogleContainerTools/distroless/blob/main/base/base.bzl#L8C1-L9C1
USER 65532

ENTRYPOINT ["/kubernetes-event-exporter"]
