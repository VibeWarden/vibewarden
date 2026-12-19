# VibeWarden Next.js example — Dockerfile
#
# Multi-stage build leveraging Next.js standalone output mode.
# next.config.js sets output: 'standalone' so the runtime image
# only needs the files copied from .next/standalone.

# ---------------------------------------------------------------------------
# Stage 1: install dependencies
# ---------------------------------------------------------------------------
FROM node:26-alpine AS deps

WORKDIR /app

COPY package.json package-lock.json* ./
RUN npm ci

# ---------------------------------------------------------------------------
# Stage 2: build
# ---------------------------------------------------------------------------
FROM node:26-alpine AS builder

WORKDIR /app

COPY --from=deps /app/node_modules ./node_modules
COPY . .

RUN npm run build

# ---------------------------------------------------------------------------
# Stage 3: runtime
# ---------------------------------------------------------------------------
FROM node:26-alpine

WORKDIR /app

ENV NODE_ENV=production

# --chown so the `node` user below owns /app: the standalone server creates
# .next/cache at runtime, which fails on a root-owned tree.
COPY --from=builder --chown=node:node /app/.next/standalone ./
COPY --from=builder --chown=node:node /app/.next/static ./.next/static
COPY --from=builder --chown=node:node /app/public* ./public/

# Run as the unprivileged `node` user that the official image already ships
# (uid 1000). Port 3000 is unprivileged, so nothing here needs root.
USER node

# The app listens on port 3000 by default.
EXPOSE 3000

ENV PORT=3000
ENV HOSTNAME="0.0.0.0"

CMD ["node", "server.js"]
