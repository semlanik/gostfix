#!/bin/sh
# Runs postfix and gostfix together, see docker/gostfix.Dockerfile.
#
#   entrypoint.sh               start the mail server
#   entrypoint.sh manage ARGS   run gostfixmanage ARGS
#   entrypoint.sh healthcheck   check that every server listens
#
# TLS_CERT and TLS_KEY are the certificate files inside the container.
set -eu

install_config() {
    install -o root -g root -m 0644 /config/main.cf /config/master.cf /etc/postfix/
    install -o root -g root -m 0644 /config/main.ini /config/gostfix.json /gostfix/data/
}

prepare_mail() {
    mkdir -p /postfix/attachments
    if [ ! -f /postfix/vmailbox.lmdb ]; then
        : > /tmp/vmailbox
        postmap lmdb:/tmp/vmailbox
        mv /tmp/vmailbox.lmdb /postfix/vmailbox.lmdb
    fi
    chown gostfix:gostfix /postfix /postfix/attachments /postfix/vmailbox.lmdb
    chmod 0755 /postfix
    chmod 0644 /postfix/vmailbox.lmdb
}

# Postfix and gostfix read their own copies: the originals may be readable by
# root only and are replaced by certbot at any time.
install_tls() {
    install -d -o root -g root -m 0700 /etc/postfix/tls
    install -d -o gostfix -g gostfix -m 0700 /run/gostfix/tls
    install -o root -g root -m 0600 "$TLS_KEY" /etc/postfix/tls/key.pem
    install -o root -g root -m 0644 "$TLS_CERT" /etc/postfix/tls/cert.pem
    # The certificate goes last, gostfix reloads the pair when it changes.
    install -o gostfix -g gostfix -m 0400 "$TLS_KEY" /run/gostfix/tls/key.pem
    install -o gostfix -g gostfix -m 0444 "$TLS_CERT" /run/gostfix/tls/cert.pem
}

tls_changed() {
    [ -r "$TLS_CERT" ] && [ -r "$TLS_KEY" ] || return 1
    ! cmp -s "$TLS_CERT" /etc/postfix/tls/cert.pem || ! cmp -s "$TLS_KEY" /etc/postfix/tls/key.pem
}

# port_of prints the port of an address of postfix.
port_of() {
    echo "${1##*:}"
}

# gostfix takes these ports from main.cf, too.
healthcheck() {
    ports="25 65200"
    settings=$(postconf -hx virtual_transport smtpd_sasl_path)
    transport=$(echo "$settings" | sed -n 1p)
    sasl=$(echo "$settings" | sed -n 2p)
    case "$transport" in
    lmtp:*) ports="$ports $(port_of "$transport")" ;;
    esac
    case "$sasl" in
    inet:127.0.0.1:* | inet:\[127.0.0.1]:* | inet:localhost:* | inet:\[localhost]:*) ports="$ports $(port_of "$sasl")" ;;
    *) ports="$ports 65201" ;;
    esac
    listening=$(netstat -ltn)
    for port in $ports; do
        case "$listening" in
        *":$port "*) ;;
        *) return 1 ;;
        esac
    done
}

if [ "${1:-}" = "healthcheck" ]; then
    healthcheck
    exit
fi

# Has to work whatever is wrong with configuration, data or database.
if [ "${1:-}" = "manage" ] && [ "${2:-}" = "version" ]; then
    shift
    exec /gostfix/bin/gostfixmanage "$@"
fi

install_config

# They work on data that this gostfix can't use, so nothing may touch it before.
if [ "${1:-}" = "manage" ]; then
    case "${2:-}" in
    check-format)
        shift
        exec /gostfix/bin/gostfixmanage "$@"
        ;;
    migrate)
        shift
        exec su-exec gostfix /gostfix/bin/gostfixmanage "$@"
        ;;
    esac
fi

# Postfix appends to mailboxes without gostfix, so the check comes first. It
# runs as root, because a new directory doesn't belong to gostfix yet.
if ! /gostfix/bin/gostfixmanage check-format -init; then
    echo "gostfix can't use this data, nothing was started. Run gostfixwizard to update or to go back." >&2
    exit 1
fi
prepare_mail

if [ "${1:-}" = "manage" ]; then
    shift
    exec su-exec gostfix /gostfix/bin/gostfixmanage "$@"
fi

for file in "$TLS_CERT" "$TLS_KEY"; do
    if [ ! -r "$file" ]; then
        echo "TLS file $file is missing. Run gostfixwizard again to create the certificate." >&2
        exit 1
    fi
done
install_tls

chown root:root /var/spool/postfix
chmod 0755 /var/spool/postfix

postfix start-fg &
postfix_pid=$!
su-exec gostfix /gostfix/bin/gostfix &
gostfix_pid=$!

stop_all() {
    kill -TERM "$gostfix_pid" 2>/dev/null || true
    postfix stop 2>/dev/null || true
    wait "$gostfix_pid" 2>/dev/null || true
    wait "$postfix_pid" 2>/dev/null || true
}
trap 'stop_all; exit 0' TERM INT

seconds=0
while kill -0 "$postfix_pid" 2>/dev/null && kill -0 "$gostfix_pid" 2>/dev/null; do
    # "wait" lets the trap run at once, a foreground sleep would delay it.
    sleep 5 &
    wait $! || true
    seconds=$((seconds + 5))
    if [ "$seconds" -ge 60 ]; then
        seconds=0
        if tls_changed; then
            echo "TLS certificate changed, reloading"
            install_tls
            postfix reload || true
        fi
    fi
done

echo "postfix or gostfix has exited, stopping the container" >&2
stop_all
exit 1
