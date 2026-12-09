# CPAMI is a static binary with embedded templates: build it, then copy it into
# an empty image. The binary is the only file. There is no CA bundle, no shell, no
# user database (so the container runs as root, with every capability dropped) and
# no timezone data. The gateway and OpenScale are both HTTPS, so the pod mounts
# the CA bundle from a ConfigMap (see deploy/cpami.yaml) and the config file from
# a Secret.
#
#   docker build -f deploy/Dockerfile -t registry.example/cpami:dev \
#     --build-arg VERSION=0.1.0 --build-arg COMMIT=$(git rev-parse --short HEAD) \
#     --build-arg DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ) .
FROM golang:1.27-alpine AS build

ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown

WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" -o /out/cpami .

FROM scratch

COPY --from=build /out/cpami /cpami

EXPOSE 8099
ENTRYPOINT ["/cpami"]
CMD ["serve"]
