FROM golang:1.23-alpine AS builder

RUN go install github.com/pressly/goose/v3/cmd/goose@latest


WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /app/personAPI ./cmd/server/main.go

FROM alpine:3.19
RUN apk --no-cache add ca-certificates

WORKDIR /app
COPY --from=builder /app/personAPI .
COPY --from=builder /app/migrations ./migrations
COPY --from=builder /go/bin/goose /usr/local/bin/goose

EXPOSE 8080
CMD ["./personAPI"]


