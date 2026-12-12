FROM golang:1.26.12-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /undo-town ./cmd/undo-town

FROM alpine:3.23
RUN adduser -D -u 10001 undo && mkdir /history && chown undo /history
COPY --from=build /undo-town /usr/local/bin/undo-town
USER undo
ENV HISTORY_DIR=/history ADDR=0.0.0.0:8090
VOLUME /history
EXPOSE 8090
ENTRYPOINT ["undo-town"]
CMD ["record"]
