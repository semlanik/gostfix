FROM golang:alpine as build

RUN apk add build-base
RUN apk add protobuf protobuf-dev

WORKDIR /postfix
COPY ./transport ./

RUN go mod init gostfixtransport
RUN go build

FROM alpine:latest
RUN apk add postfix
RUN adduser gostfix -S

COPY --from=build /postfix/gostfixtransport /postfix/gostfixtransport

COPY templates/postfix/main.cf /etc/postfix
COPY templates/postfix/master.cf /etc/postfix

COPY templates/postfix/transport /postfix
RUN postmap lmdb:/postfix/transport

CMD ["/usr/sbin/postfix", "start-fg"]
