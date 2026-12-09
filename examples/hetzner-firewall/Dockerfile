# syntax=docker/dockerfile:1.7
# Builds the operator image from a copy of this example whose go.mod has no replace line.
FROM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -ldflags="-s -w" -o /out/block .

FROM alpine:3.24
RUN apk upgrade --no-cache && adduser -D -u 10001 block
COPY --from=build /out/block /app/block
USER block
EXPOSE 8080
ENTRYPOINT ["/app/block"]
