FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/demo-http ./cmd/demo-http
RUN CGO_ENABLED=0 go build -o /demo-http ./cmd/demo-http

FROM alpine:latest
COPY --from=build /demo-http /usr/local/bin/demo-http
EXPOSE 3000
ENTRYPOINT ["/usr/local/bin/demo-http"]
