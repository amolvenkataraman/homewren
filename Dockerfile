# SPDX-License-Identifier: AGPL-3.0-or-later
# The HCP server: one static binary. The web client is a separate project (web/), hosted elsewhere.
FROM docker.io/library/golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hcpd ./cmd/hcpd

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /hcpd /hcpd
ENV HCP_DATA_DIR=/data
VOLUME /data
EXPOSE 8443
USER nonroot
ENTRYPOINT ["/hcpd"]
