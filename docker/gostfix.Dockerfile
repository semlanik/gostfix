# gostfix and postfix in one container. Built and configured by gostfixwizard.
FROM golang:1.26-alpine AS build

RUN apk add --no-cache build-base protobuf-dev

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The commit, .git isn't here. gostfixwizard sets it.
ARG GOSTFIX_REVISION=
RUN go install google.golang.org/protobuf/cmd/protoc-gen-go \
    && protoc --go_out=. -Icommon common/gostfix.proto \
    && protoc --go_out=. -Iservice service/service.proto \
    && mkdir -p /out \
    && go build -ldflags "-X gostfix/common.revision=$GOSTFIX_REVISION" -o /out/ . ./gostfixmanage ./transport

FROM alpine:3.23

RUN apk add --no-cache postfix su-exec tzdata \
    && addgroup -g 1500 gostfix \
    && adduser -S -D -H -u 1500 -G gostfix gostfix

COPY --from=build /out/ /gostfix/bin/
COPY web/templates /gostfix/data/templates
COPY web/css /gostfix/data/css
COPY web/js /gostfix/data/js
COPY web/assets /gostfix/data/assets
COPY docker/entrypoint.sh /entrypoint.sh
RUN chmod 755 /entrypoint.sh

WORKDIR /gostfix
EXPOSE 25 587 65200
VOLUME ["/postfix", "/var/spool/postfix"]
HEALTHCHECK --interval=15s --timeout=5s --start-period=90s --retries=4 \
    CMD for port in 25 65200 65201; do netstat -ltn | grep -q ":$port " || exit 1; done

ENTRYPOINT ["/entrypoint.sh"]
