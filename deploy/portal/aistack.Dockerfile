FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10002 aistack && mkdir -p /app/runtime && chown aistack /app/runtime
COPY server /app/server
COPY config.yaml /app/configs/config.yaml
USER aistack
WORKDIR /app
ENTRYPOINT ["/app/server", "--config", "/app/configs/config.yaml"]
