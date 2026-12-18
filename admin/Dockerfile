FROM golang:1.23-alpine AS builder
WORKDIR /app
COPY main.go .
RUN go mod init quant-ops-gateway && CGO_ENABLED=0 go build -ldflags="-s -w" -o quant-gateway main.go

FROM alpine:3.20
COPY --from=builder /app/quant-gateway /usr/local/bin/quant-gateway
EXPOSE 80
CMD ["quant-gateway"]


