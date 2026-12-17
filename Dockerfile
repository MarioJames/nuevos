# syntax=docker/dockerfile:1
FROM node:24-slim AS node
WORKDIR /src
COPY package.json pnpm-lock.yaml ./
RUN npm install -g "$(node -p 'require("./package.json").packageManager')" && pnpm install --frozen-lockfile

FROM golang:1.27 AS build
WORKDIR /src
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /src/node_modules ./node_modules
COPY go.mod go.sum ./
COPY server/go.mod server/go.sum ./server/
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go run ./cmd/pack -o /out

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/nuevos /nuevos
COPY --from=build /out/web /web
ENV NUEVOS_LISTEN=:3011 NUEVOS_WEB=/web
ENTRYPOINT ["/nuevos"]
