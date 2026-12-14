# The egress guard's image holds the guard and a CA bundle, built from this repository's source with no build id or local path in it.
# Build it from the repository's root, since the guard's module builds against the kit beside it:
# docker build --platform linux/amd64 -f cmd/egress-guard/Dockerfile -t egress-guard .
FROM docker.io/library/golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY contract contract
COPY helpers/reportproof helpers/reportproof
COPY helpers/egressnames helpers/egressnames
COPY cmd/egress-guard cmd/egress-guard
RUN cd cmd/egress-guard \
 && CGO_ENABLED=0 GOTOOLCHAIN=local go build -mod=readonly -trimpath -ldflags='-s -w -buildid=' -o /out/egress-guard .

# The guard verifies the reach route's certificate against the CA bundle of the pinned alpine image, which no package
# install has touched.
FROM docker.io/library/alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS ca

FROM scratch
COPY --from=ca /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/egress-guard /egress-guard
USER 65532:65532
ENTRYPOINT ["/egress-guard"]
