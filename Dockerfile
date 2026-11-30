# cammap-relay: a single static Go binary in a scratch image.
# The service stores nothing, so the image needs no data directory,
# no shell, and no writable paths.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/cammap-relay .

FROM scratch
COPY --from=build /out/cammap-relay /cammap-relay
EXPOSE 8080
ENV PORT=8080
ENTRYPOINT ["/cammap-relay"]
