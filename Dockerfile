FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY src/ src/
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/bot ./src/cmd/bot

FROM --platform=$BUILDPLATFORM debian:trixie-slim AS converters
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip xz-utils
WORKDIR /downloads
ARG TARGETARCH
RUN set -eu; \
    case "$TARGETARCH" in \
        arm64) calibre_arch=arm64; \
            calibre_sha=903d7b97ae6eadb3a052139f12aac5747a2f20a28a0cf5a4c1eb106a1a46c4ba; \
            fbc_sha=4bf25aeaeb5954943e560a9c3e011708c9b4a00b38ebef7bda6b27b9c7e89273 ;; \
        amd64) calibre_arch=x86_64; \
            calibre_sha=170e9d92f522a9fa0f9d4f66598d0431ebf5fed81c4874131117d132f2d470de; \
            fbc_sha=8f589d99cb52545f96380189adf0e7ae3e48f00cf5ca48cd56b2b222284b7c60 ;; \
        *) echo "Unsupported architecture: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 3 -o fbc.zip "https://github.com/rupor-github/fb2cng/releases/download/v2.2.1/fbc-linux-${TARGETARCH}.zip"; \
    echo "$fbc_sha  fbc.zip" | sha256sum -c -; \
    unzip fbc.zip fbc; \
    install -D -m 0755 fbc /out/fbc; \
    curl -fsSL --retry 3 -o calibre.txz "https://download.calibre-ebook.com/9.21.0/calibre-9.21.0-${calibre_arch}.txz"; \
    echo "$calibre_sha  calibre.txz" | sha256sum -c -; \
    mkdir /out/calibre; \
    tar -xJf calibre.txz -C /out/calibre
# The upstream locales directory is private to the archive owner.
RUN chmod -R a+rX /out/calibre/resources/locales

FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates fonts-dejavu-core libasound2t64 libdbus-1-3 libegl1 libfontconfig1 \
        libgl1 libnss3 libopengl0 libxcb-cursor0 libxcomposite1 libxdamage1 libxfixes3 libxi6 libxkbfile1 libxkbcommon0 \
        libxkbcommon-x11-0 libxrandr2 libxtst6 \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o 65532 -g 65532 /app/data /home/bot
COPY --from=build /out/bot /app/bot
COPY --from=converters /out/fbc /usr/local/bin/fbc
COPY --from=converters /out/calibre /opt/calibre
ENV HOME=/home/bot QT_QPA_PLATFORM=offscreen PATH=/opt/calibre:/usr/local/bin:/usr/bin:/bin
WORKDIR /app
USER 65532:65532
ENTRYPOINT ["/app/bot"]
CMD ["run"]
