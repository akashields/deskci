# Lightweight DeskCI Registration / Pool Broker for AKS or Docker.
# Copy both Linux and Windows binaries from dist/ so vanilla Kubernetes initContainers
# can download either agent directly from GET /api/broker/agent/{os}/{arch}.
FROM alpine:3.20
RUN apk add --no-cache ca-certificates && mkdir -p /usr/local/share/deskci
COPY deskci-linux-amd64 /usr/local/bin/deskci
COPY deskci-linux-amd64 /usr/local/share/deskci/deskci-linux-amd64
COPY deskci-windows-amd64.exe /usr/local/share/deskci/deskci-windows-amd64.exe
EXPOSE 5060
ENTRYPOINT ["/usr/local/bin/deskci", "broker", "--listen", "0.0.0.0:5060"]
