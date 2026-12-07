FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/railyard ./cmd/railyard

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/railyard /usr/local/bin/railyard
USER nonroot:nonroot
EXPOSE 8746
ENTRYPOINT ["/usr/local/bin/railyard"]
CMD ["serve", "-demo", "-addr", "0.0.0.0:8746", "-listen-any"]
