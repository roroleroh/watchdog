# ── Stage 1: build ──────────────────────────────────────────────────────────
FROM node:22-alpine AS builder

WORKDIR /app

# Install dependencies first (cached layer)
COPY package.json package-lock.json ./
RUN npm ci --legacy-peer-deps

# Copy source and build
COPY . .
RUN npm run build

# Prune dev dependencies
RUN npm prune --production --legacy-peer-deps

# ── Stage 2: runtime ─────────────────────────────────────────────────────────
FROM node:22-alpine AS runner

# Non-root user
RUN addgroup -S watchdog && adduser -S -G watchdog watchdog

WORKDIR /app

# Copy built artefacts and production node_modules only
COPY --from=builder --chown=watchdog:watchdog /app/build ./build
COPY --from=builder --chown=watchdog:watchdog /app/node_modules ./node_modules
COPY --from=builder --chown=watchdog:watchdog /app/package.json ./package.json

USER watchdog

ENV NODE_ENV=production
ENV PORT=3000
ENV HOST=0.0.0.0

EXPOSE 3000

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://localhost:3000/healthz || exit 1

CMD ["node", "build/index.js"]
