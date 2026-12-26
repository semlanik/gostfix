#!/bin/sh
# Makes ../js/api.js, needed after changes of api.proto or index.js. It needs
# protoc and npm. The result is in git, so that building gostfix needs neither.
set -eu
cd "$(dirname "$0")"
proto=../../api/gostfix/v1/api.proto

npm ci --ignore-scripts --no-audit --no-fund
rm -rf gen
mkdir gen
protoc --plugin=node_modules/.bin/protoc-gen-es --es_out=gen --es_opt=target=js -I../../api "$proto"
node_modules/.bin/esbuild index.js --bundle --minify --format=iife --global-name=api \
    --target=es2020 --legal-comments=inline --outfile=gen/api.js

{
    echo "/* api.proto sha256:$(sha256sum "$proto" | cut -d ' ' -f 1) */"
    echo '/* Made by web/api/build.sh with @connectrpc/connect, @connectrpc/connect-web and'
    echo ' * @bufbuild/protobuf. Their licences are in api.LICENSE.txt. */'
    cat gen/api.js
} > ../js/api.js
