# syntax=docker/dockerfile:1
FROM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY api ./api
COPY app ./app
COPY business ./business
COPY internal ./internal
ENV CGO_ENABLED=0

FROM source AS test
RUN --mount=type=cache,target=/root/.cache/go-build \
    test -z "$(gofmt -l api app business internal)" && go vet ./... && go test -count=1 ./...

FROM source AS build
RUN --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/ ./api/services/shortener ./api/tooling/migrate

FROM busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec AS redirect-target
COPY tests/fixtures/redirect-target/ /site/
USER 10001:10001
CMD ["busybox","httpd","-f","-p","8080","-h","/site"]

FROM scratch AS runtime
COPY --from=source /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/ /
USER 10001:10001
EXPOSE 8080
CMD ["/shortener"]
