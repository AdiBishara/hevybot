# ── Stage 1: Build ──────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS builder

WORKDIR /app

# Install git (go mod needs it to fetch modules from GitHub)
# Install ca-certificates so HTTPS fetches work during build
RUN apk add --no-cache git ca-certificates

# Copy ALL source first — go mod tidy needs to scan imports to know
# which dependencies are actually used before it can fetch them.
COPY . .

# Fetch dependencies using the committed go.sum
RUN go mod download

# Compile statically-linked binaries (no libc dependency) for both the
# HTTP/publisher process and the standalone queue consumer.
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /bot ./cmd/bot
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /worker ./cmd/worker

# ── Stage 2: Minimal runtime image ──────────────────────────────────────────
FROM scratch

# CA certs are required at runtime for HTTPS calls to Turso, Telegram, Gemini
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# Both binaries ship in the image; the compose/worker service overrides the
# entrypoint to /worker. Defaults to the bot.
COPY --from=builder /bot /bot
COPY --from=builder /worker /worker

EXPOSE 8080

ENTRYPOINT ["/bot"]
