FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY src/ src/
RUN mkdir -p /out/data
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/bot ./src/cmd/bot

FROM gcr.io/distroless/static-debian13:nonroot
WORKDIR /app
COPY --from=build /out/bot /app/bot
COPY --from=build --chown=65532:65532 /out/data/ /app/data/
USER 65532:65532
ENTRYPOINT ["/app/bot"]
CMD ["run"]
