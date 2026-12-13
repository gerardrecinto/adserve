FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/adserver ./cmd/adserver
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/adserver /adserver
EXPOSE 8080 9090
ENTRYPOINT ["/adserver"]
