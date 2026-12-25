FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/proxy ./cmd/proxy
COPY internal ./internal
RUN CGO_ENABLED=0 go build -o /proxy ./cmd/proxy

FROM alpine:latest
COPY --from=build /proxy /usr/local/bin/reverse-proxy
EXPOSE 8080 2222
ENTRYPOINT ["/usr/local/bin/reverse-proxy"]
CMD ["-config", "/etc/reverse-proxy.json"]
