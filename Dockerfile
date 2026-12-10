FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY migrations ./migrations
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /music .

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
RUN mkdir -p /var/lib/music && chown 65532:65532 /var/lib/music && chmod 700 /var/lib/music
COPY --from=build /music /usr/local/bin/music
USER 65532:65532
ENV LISTEN_ADDR=0.0.0.0:8080 MUSIC_DATA_DIR=/var/lib/music
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/music"]
