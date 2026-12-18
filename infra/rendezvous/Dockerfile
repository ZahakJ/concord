# Builds Concord's rendezvous/relay node for deployment (e.g. fly.io).
# Build context is the repo root so the vendored third_party/mls-go replace
# directive resolves.
FROM golang:1.26 AS build
WORKDIR /src
COPY . .
# Pure-Go build (no cgo): the rendezvous node uses only libp2p + the DHT.
RUN CGO_ENABLED=0 go build -trimpath -o /rendezvous ./cmd/rendezvous

# nonroot tag, pinned by digest: the node binds only ports above 1024 and
# writes no files (its identity comes from CONCORD_RELAY_SEED), so it needs no root.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /rendezvous /rendezvous
ENV PORT=4001
EXPOSE 4001/tcp
EXPOSE 4001/udp
USER nonroot:nonroot
ENTRYPOINT ["/rendezvous"]
