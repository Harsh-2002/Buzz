# syntax=docker/dockerfile:1

# Buzz is one Go binary with the SvelteKit production build embedded. This is
# the only production container definition. .dockerignore keeps fixtures,
# reports, tests, local data, and keys out of the build context.

FROM node:24-alpine AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build \
    && test -f build/200.html

FROM golang:1.26-alpine AS backend
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY backend/ ./
# Start from an empty embed tree. A local frontend build or .gitkeep must never
# be the UI that ships; the frontend stage above is the only source.
RUN rm -rf ./internal/web/dist && mkdir -p ./internal/web/dist
COPY --from=frontend /src/frontend/build ./internal/web/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /music ./cmd/music \
    && mkdir -p /data \
    && chown 65532:65532 /data \
    && chmod 0700 /data

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="Buzz" \
      org.opencontainers.image.source="https://github.com/Harsh-2002/Buzz" \
      org.opencontainers.image.description="Jellyfin music, live radio, and listening together in one app"
COPY --from=backend --chown=65532:65532 /music /music
# The backend stage creates /data with mode 0700 owned by 65532, so a named
# volume seeded from the image inherits the tight mode; the app creates
# database and key files as 0600 inside it.
COPY --from=backend --chown=65532:65532 --chmod=0700 /data /data
# MUSIC_PUBLIC_ORIGIN is intentionally not set here. Set the exact external
# HTTPS origin at deploy time; an image default would be wrong for every other
# deployment and would hide a missing production setting.
ENV MUSIC_ADDR=0.0.0.0:8090 \
    MUSIC_DATA_DIR=/data
USER nonroot:nonroot
EXPOSE 8090
VOLUME ["/data"]
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD ["/music", "healthcheck"]
ENTRYPOINT ["/music"]
