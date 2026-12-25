# Build from repo root: docker build -f docs/Dockerfile -t gapp-docs .
FROM node:22-slim AS web
WORKDIR /repo
COPY package.json package-lock.json ./
COPY client ./client
COPY react ./react
RUN npm ci && npm run build
WORKDIR /repo/docs/client
COPY docs/client/package.json ./
RUN npm install --no-audit --no-fund
COPY docs/client ./
RUN npm run build

FROM golang:1.24-alpine AS go
WORKDIR /repo
COPY go.mod go.sum *.go ./
COPY docs/server ./docs/server
WORKDIR /repo/docs/server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gapp-docs .

FROM scratch
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=go /out/gapp-docs /gapp-docs
COPY --from=web /repo/docs/server/public /public
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/gapp-docs"]
