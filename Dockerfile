# syntax=docker/dockerfile:1

# Build a static binary, then ship it on a minimal base image.
FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/netledger ./cmd/netledger

FROM alpine:3
RUN adduser -D -u 10001 netledger && mkdir -p /data && chown netledger:netledger /data
COPY --from=build /out/netledger /usr/local/bin/netledger
USER netledger
WORKDIR /data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["netledger"]
CMD ["serve", "--db", "/data/netledger.db", "--addr", ":8080"]
