FROM alpine:latest

RUN apk add pwgen

RUN mkdir -p /out/secrets
RUN echo root > /out/secrets/dbuser
RUN pwgen -N 1 -s 18 > /out/secrets/dbpassword

CMD cp -a /out/* /data/
