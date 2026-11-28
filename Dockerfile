FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /silicon-queue ./cmd/silicon-queue

FROM scratch
COPY --from=build /silicon-queue /silicon-queue
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/silicon-queue"]
