# --- build stage -----------------------------------------------------------
FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/console ./cmd/console

# --- run stage -------------------------------------------------------------
FROM alpine:3.20
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /out/console /usr/local/bin/console
RUN mkdir -p /data && chown -R app:app /data
USER app
ENV STATE_FILE=/data/state.json
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=2s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/api/health || exit 1
ENTRYPOINT ["/usr/local/bin/console"]
CMD ["-addr", ":8080"]
