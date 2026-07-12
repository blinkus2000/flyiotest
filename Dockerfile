FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /bin/server ./cmd/server

FROM alpine:3.21
RUN adduser -D app
USER app
COPY --from=build /bin/server /server
EXPOSE 8080
CMD ["/server"]
