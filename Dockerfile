# SPDX-License-Identifier: AGPL-3.0-or-later
# The HFCP server: one static binary. The web client is a separate project (web/), hosted elsewhere.
FROM docker.io/library/golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party ./third_party
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY spec ./spec
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /homewren ./cmd/homewren
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /homewren /homewren
# homewren's own user must be able to write there; a new volume takes over this owner.
COPY --from=build --chown=nonroot:nonroot /data /data
ENV HOMEWREN_DATA_DIR=/data
VOLUME /data
EXPOSE 8443
USER nonroot
ENTRYPOINT ["/homewren"]
