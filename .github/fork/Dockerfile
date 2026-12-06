# syntax=docker/dockerfile:1
# This fork's image (.github/fork/images.json). Upstream's image is its Dockerfile around a
# binary that goreleaser built for the release (make dist: the admin frontend, the Go binary and
# stuffbin packing the static files into it). Here the same make dist runs in a build stage, for
# the machine's own architecture, and the official Dockerfile's steps follow.
# The newest Go builds any release's go.mod; the image would refuse a newer one than its own.
FROM golang:1 AS go

FROM node:22-trixie AS build
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/root/go/bin:$PATH \
    CGO_ENABLED=0
WORKDIR /src
COPY . .
ARG APP_VERSION=0.0.0
RUN make dist LISTMONK_VERSION=v${APP_VERSION}

# From here as upstream's Dockerfile.
FROM alpine:latest

RUN apk --no-cache add ca-certificates tzdata shadow su-exec

WORKDIR /listmonk

COPY --from=build /src/listmonk .
COPY config.toml.sample config.toml

COPY docker-entrypoint.sh /usr/local/bin/

RUN chmod +x /usr/local/bin/docker-entrypoint.sh

EXPOSE 9000

ENTRYPOINT ["docker-entrypoint.sh"]

CMD ["./listmonk"]
