FROM --platform=$BUILDPLATFORM node:26.5.0-alpine@sha256:e88a35be04478413b7c71c455cd9865de9b9360e1f43456be5951032d7ac1a66 AS console
WORKDIR /web
COPY web/package*.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS tools
RUN apk add --no-cache bash curl bzip2
WORKDIR /src
COPY scripts/tools.sh scripts/
ARG TARGETARCH
RUN bash scripts/tools.sh restic "linux-$TARGETARCH" && mv ".tools/linux-$TARGETARCH/restic" /restic

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
ENV GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY --from=console /web/static/dist/ web/static/dist/
ARG TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -mod=readonly -trimpath -o /backup-hub ./cmd/backup-hub

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
RUN apk add --no-cache ca-certificates curl openssh-client postgresql17-client tzdata \
    && addgroup -g 10001 backup && adduser -D -u 10001 -G backup backup \
    && mkdir /source
COPY --from=tools /restic /usr/local/bin/restic
COPY --from=build /backup-hub /usr/local/bin/backup-hub
COPY --chmod=755 deploy/entrypoint.sh /usr/local/bin/entrypoint
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/entrypoint"]
CMD ["--help"]
