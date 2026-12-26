# gostfix and postfix in one container. Built and configured by gostfixwizard.
FROM golang:1.27-alpine AS build

RUN apk add --no-cache build-base protobuf-dev

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# The commit, .git isn't here. gostfixwizard sets it.
ARG GOSTFIX_REVISION=
RUN go install tool \
    && protoc --go_out=. -Icommon common/gostfix.proto \
    && protoc --go_out=. -Iservice service/service.proto \
    && protoc --go_out=. --go_opt=module=gostfix --go-grpc_out=. --go-grpc_opt=module=gostfix -Iapi api/gostfix/v1/api.proto \
    && mkdir -p /out \
    && go build -ldflags "-X gostfix/internal/build.revision=$GOSTFIX_REVISION" -o /out/ . ./gostfixmanage ./transport

FROM alpine:3.25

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
    CMD /entrypoint.sh healthcheck

ENTRYPOINT ["/entrypoint.sh"]
