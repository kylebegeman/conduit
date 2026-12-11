FROM golang:1.26.11-alpine AS builder
ARG VERSION=0.2.0
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X github.com/kylebegeman/conduit/internal/proxy.Version=${VERSION#v}" -o /out/conduit ./cmd/conduit

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/conduit /conduit
EXPOSE 8317
ENTRYPOINT ["/conduit"]
