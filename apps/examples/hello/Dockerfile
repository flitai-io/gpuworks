# The hello example app: one static Go binary on an empty base image.
# `docker compose build` in this directory builds it; the build context is
# this directory and the program (main.go, platform.go) uses the standard
# library only.
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY main.go platform.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hello main.go platform.go

FROM scratch
COPY --from=build /hello /hello
CMD ["/hello", "serve"]
