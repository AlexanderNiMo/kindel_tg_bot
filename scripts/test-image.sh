#!/bin/sh
set -eu

image=${1:?expected image name}
platforms=${2:-$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')}
work=$(mktemp -d)
container=
cleanup() {
    if [ -n "$container" ]; then docker rm -f "$container" >/dev/null; fi
    rm -rf "$work"
}
trap cleanup EXIT
checker_zip="${EPUBCHECK_ZIP:-$work/epubcheck.zip}"
if [ -z "${EPUBCHECK_ZIP:-}" ]; then
    curl -fsSL --retry 3 -o "$checker_zip" https://github.com/w3c/epubcheck/releases/download/v5.4.0/epubcheck-5.4.0.zip
fi
printf '%s  %s\n' 33350c61038e71dfb3d45a76aed04bf5481e6d5500cb780f6e98db8bbd15a28c "$checker_zip" | shasum -a 256 -c -
unzip -q "$checker_zip" -d "$work"
for platform in $(printf '%s' "$platforms" | tr ',' ' '); do
    case "$platform" in
        linux/arm64|linux/amd64) arch=${platform#linux/} ;;
        *) echo "Unsupported platform: $platform" >&2; exit 1 ;;
    esac
    echo "Testing $image on $platform"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c ./src/cmd/bot -o "$work/bot.test"
    results="$work/$arch"
    mkdir "$results"
    container=$(docker create --pull never --platform "$platform" --network none --hostname localhost \
        --mount "type=bind,src=$work/bot.test,dst=/test,readonly" \
        --mount "type=bind,src=$PWD/testdata,dst=/repo/testdata,readonly" \
        --workdir /repo/src/cmd/bot --entrypoint /bin/sh "$image" -ec '
            test "$(id -u):$(id -g)" = 65532:65532
            test -w "$HOME"
            test -w /tmp
            test -w /app/data
            test -s /etc/ssl/certs/ca-certificates.crt
            fbc --version | grep -F "fbc version 2.2.1 ("
            ebook-convert --version | grep -F "(calibre 9.21.0)"
            mkdir /tmp/results
            exec /test -test.run "^TestRegistrationAndRestart$" -test.v -test.artifacts -test.outputdir /tmp/results
        ')
    docker start -a "$container"
    test "$(docker inspect --format '{{.State.ExitCode}}' "$container")" -eq 0
    docker cp "$container:/tmp/results/." "$results"
    docker rm "$container" >/dev/null
    container=
    for scenario in primary fallback; do
        set -- "$results"/_artifacts/src/cmd/bot/TestRegistrationAndRestart__FB2_delivery__"$scenario"/*/attachment.epub
        test "$#" -eq 1 && test -s "$1" || exit 1
        docker run --rm --network none \
            --mount "type=bind,src=$work/epubcheck-5.4.0,dst=/check,readonly" \
            --mount "type=bind,src=$1,dst=/attachment.epub,readonly" \
            --entrypoint java eclipse-temurin:21-jre -jar /check/epubcheck.jar --failonwarnings /attachment.epub
    done
done
