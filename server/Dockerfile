# Backend Dockerfile
ARG GO_VERSION=1.26.12
FROM golang:${GO_VERSION}-alpine AS build
ARG BUILD_COMMIT=docker
WORKDIR /app
COPY . .
ENV GOTOOLCHAIN=local
RUN apk add --no-cache build-base git && \
    BUILD_TIME=$(date -u +%Y-%m-%dT%H:%M:%SZ) && \
    go build -ldflags "-X oneclickvirt/constant.BuildCommit=${BUILD_COMMIT} -X oneclickvirt/constant.BuildTime=${BUILD_TIME} -X oneclickvirt/constant.BuildSignature=unofficial-docker" -o oneclickvirt .

FROM alpine:3.20
WORKDIR /app
COPY --from=build /app/oneclickvirt /app/
COPY config.yaml /app/config.yaml
EXPOSE 8080
ENTRYPOINT ["/app/oneclickvirt"]
