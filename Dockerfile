FROM node:24-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts
COPY web ./
RUN npm run build

FROM golang:1.26.12-alpine AS builder
ARG VERSION
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY scripts/notices.sh ./scripts/
COPY --from=web-builder /src/internal/ui/dist ./internal/ui/dist
RUN flags="-s -w" && \
    if [ -n "$VERSION" ]; then flags="$flags -X github.com/kylebegeman/conduit/internal/proxy.Version=${VERSION#v}"; fi && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="$flags" -o /out/conduit ./cmd/conduit
RUN CGO_ENABLED=0 GOOS=linux sh scripts/notices.sh > /out/THIRD-PARTY-NOTICES.txt

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/conduit /conduit
COPY LICENSE LICENSE-CLIProxyAPI /licenses/
COPY --from=builder /out/THIRD-PARTY-NOTICES.txt /licenses/
EXPOSE 8317 8318
ENTRYPOINT ["/conduit"]
