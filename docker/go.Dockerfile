FROM golang:alpine AS build

RUN apk add --no-cache build-base lmdb-dev protobuf protobuf-dev

WORKDIR /gostfix

COPY . .
RUN mkdir -p bin \
    && go build -o bin/gostfix . \
    && go build -o bin/gostfixmanage ./gostfixmanage \
    && go build -o bin/transport ./transport

FROM alpine:latest
RUN apk add --no-cache lmdb postfix
RUN mkdir -p /postfix/
RUN cp -a /etc/postfix/* /postfix/
COPY templates/postfix/main.cf /postfix/
COPY --from=build /gostfix/bin /gostfix/bin

CMD ["/usr/sbin/postfix","start-fg"]
