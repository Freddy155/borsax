FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /borsax ./cmd/borsax

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /borsax /borsax
EXPOSE 8080
ENTRYPOINT ["/borsax"]
