FROM node:24-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts
COPY web ./
RUN npm run build

FROM golang:1.26.11-alpine AS builder
ARG VERSION=0.3.0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web-builder /src/internal/ui/dist ./internal/ui/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X github.com/kylebegeman/conduit/internal/proxy.Version=${VERSION#v}" -o /out/conduit ./cmd/conduit

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/conduit /conduit
COPY LICENSE LICENSE-CLIProxyAPI /licenses/
EXPOSE 8317 8318
ENTRYPOINT ["/conduit"]
