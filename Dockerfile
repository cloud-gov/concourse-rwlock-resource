FROM golang:1.22-alpine AS build
RUN apk add --no-cache git
WORKDIR /src
COPY go.mod .
RUN go mod download
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 go build -o /out/check ./cmd/check && \
    CGO_ENABLED=0 go build -o /out/in    ./cmd/in    && \
    CGO_ENABLED=0 go build -o /out/out   ./cmd/out

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /out/* /opt/resource/
RUN chmod +x /opt/resource/*
ENV GIT_SSH_COMMAND="ssh -o StrictHostKeyChecking=no"
