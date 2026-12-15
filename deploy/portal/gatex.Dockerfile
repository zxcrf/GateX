FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 10001 gatex && mkdir -p /data && chown gatex /data
COPY sub2api model_prices.json /app/
USER gatex
WORKDIR /app
ENTRYPOINT ["/app/sub2api"]
