# Lightweight DeskCI Registration / Pool Broker for AKS or Docker
FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY deskci-linux-amd64 /usr/local/bin/deskci
EXPOSE 5060
ENTRYPOINT ["/usr/local/bin/deskci", "broker", "--listen", "0.0.0.0:5060"]
