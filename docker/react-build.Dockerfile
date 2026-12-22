FROM node:18

RUN mkdir -p /opt/protobuf-javascript

WORKDIR /opt/protobuf-javascript

RUN wget https://github.com/protocolbuffers/protobuf/releases/download/v21.12/protoc-21.12-linux-x86_64.zip

RUN unzip protoc-21.12-linux-x86_64.zip

RUN wget https://github.com/protocolbuffers/protobuf-javascript/releases/download/v3.21.2/protobuf-javascript-3.21.2-linux-x86_64.tar.gz

RUN tar -xpvf protobuf-javascript-3.21.2-linux-x86_64.tar.gz -C /opt/protobuf-javascript

RUN wget https://github.com/grpc/grpc-web/releases/download/1.4.2/protoc-gen-grpc-web-1.4.2-linux-x86_64

RUN mv protoc-gen-grpc-web-1.4.2-linux-x86_64 /opt/protobuf-javascript/bin/protoc-gen-grpc-web

RUN chmod +x /opt/protobuf-javascript/bin/protoc-gen-grpc-web

RUN ls /opt/protobuf-javascript/bin/

WORKDIR /app

ENV PATH="$PATH:/opt/protobuf-javascript/bin"

COPY ./api ./api
COPY ./deployment/scripts/initapijs.sh ./deployment/scripts/initapijs.sh

RUN deployment/scripts/initapijs.sh

COPY package-lock.json package-lock.json
COPY package.json package.json

RUN npm ci

RUN npm list -depth 0

ENV NODE_OPTIONS=--openssl-legacy-provider

ENV NODE_ENV production

COPY . .

RUN npm run build

CMD cp -a ./build /out
