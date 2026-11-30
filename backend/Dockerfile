# go.mod needs Go 1.26 (River); official images set GOTOOLCHAIN=local, so match it here.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -o /api ./cmd/api

FROM alpine:3.21
RUN adduser -D app
USER app
COPY --from=build /api /api
EXPOSE 8080
CMD ["/api"]

