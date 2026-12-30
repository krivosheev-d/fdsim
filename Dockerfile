FROM golang:1.26-alpine AS builder
LABEL authors="deniskrivoseev"
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /fdsim .

FROM alpine:3.21
WORKDIR /app
COPY --from=builder /fdsim /usr/local/bin/fdsim
COPY configs/device.json /app/configs/device.json

ENTRYPOINT ["fdsim"]
CMD ["-config", "/app/configs/device.json"]
