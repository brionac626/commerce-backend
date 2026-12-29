# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS builder
WORKDIR /src

RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/commerce-core ./cmd/commerce-core && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/payment-mock ./cmd/payment-mock && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/seed ./cmd/seed

FROM alpine:3.21 AS commerce-core
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /app
COPY --from=builder /out/commerce-core /app/commerce-core
COPY brand.yaml /app/brand.yaml
USER appuser
EXPOSE 8080
ENTRYPOINT ["/app/commerce-core"]

FROM alpine:3.21 AS payment-mock
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /app
COPY --from=builder /out/payment-mock /app/payment-mock
USER appuser
EXPOSE 8081
ENTRYPOINT ["/app/payment-mock"]

FROM alpine:3.21 AS seed
RUN apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /app
COPY --from=builder /out/seed /app/seed
COPY brand.yaml /app/brand.yaml
USER appuser
ENTRYPOINT ["/app/seed"]
