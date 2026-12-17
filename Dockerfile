# syntax=docker/dockerfile:1
FROM node:22-alpine AS frontend
WORKDIR /build/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/tsconfig.json web/vite.config.js ./
COPY web/src ./src
RUN npm run build

FROM golang:1.25.7-alpine AS backend
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY db ./db
COPY --from=frontend /build/web/dist ./cmd/bifrost/frontend-dist
RUN CGO_ENABLED=0 go build -tags embed_frontend -trimpath -o /out/bifrost ./cmd/bifrost \
    && CGO_ENABLED=0 go build -trimpath -o /out/bifrost-history ./cmd/bifrost-history

FROM alpine:3.23 AS runtime-data
RUN apk add --no-cache ca-certificates tzdata

FROM scratch AS runtime
WORKDIR /app
COPY --from=runtime-data /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=runtime-data /usr/share/zoneinfo/Asia/Shanghai /usr/share/zoneinfo/Asia/Shanghai
COPY --from=runtime-data /usr/share/zoneinfo/America/New_York /usr/share/zoneinfo/America/New_York
COPY --from=backend /out/bifrost /app/bifrost
COPY --from=backend /out/bifrost-history /app/bifrost-history
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/bifrost"]
CMD ["-mode", "readonly", "-port", "8080"]
