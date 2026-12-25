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
# root only and are replaced by certbot at any time. So the copies are checked,
# and nothing is replaced by a pair that doesn't work. "set -e" doesn't count in
# a function that is called by "if".
install_tls() {
    postfix_tls=/etc/postfix/tls
    gostfix_tls=/run/gostfix/tls
    install -d -o root -g root -m 0700 "$postfix_tls" &&
        install -d -o gostfix -g gostfix -m 0700 "$gostfix_tls" &&
        install -o root -g root -m 0600 "$TLS_KEY" "$postfix_tls/key.pem.new" &&
        install -o root -g root -m 0644 "$TLS_CERT" "$postfix_tls/cert.pem.new" &&
        /gostfix/bin/gostfixmanage check-tls "$postfix_tls/cert.pem.new" "$postfix_tls/key.pem.new" &&
        install -o gostfix -g gostfix -m 0400 "$postfix_tls/key.pem.new" "$gostfix_tls/key.pem.new" &&
        install -o gostfix -g gostfix -m 0444 "$postfix_tls/cert.pem.new" "$gostfix_tls/cert.pem.new" &&
        mv -f "$gostfix_tls/key.pem.new" "$gostfix_tls/key.pem" &&
        mv -f "$gostfix_tls/cert.pem.new" "$gostfix_tls/cert.pem" &&
        mv -f "$postfix_tls/key.pem.new" "$postfix_tls/key.pem" &&
        # The last one: tls_changed compares it, so an unfinished copy is repeated.
        mv -f "$postfix_tls/cert.pem.new" "$postfix_tls/cert.pem" &&
        return 0
    rm -f "$postfix_tls/key.pem.new" "$postfix_tls/cert.pem.new" "$gostfix_tls/key.pem.new" "$gostfix_tls/cert.pem.new"
    return 1
}

tls_changed() {
    [ -r "$TLS_CERT" ] && [ -r "$TLS_KEY" ] || return 1
    ! cmp -s "$TLS_CERT" /etc/postfix/tls/cert.pem || ! cmp -s "$TLS_KEY" /etc/postfix/tls/key.pem
}

# port_of prints the port of an address of postfix.
port_of() {
    echo "${1##*:}"
}

# web_port prints the port of the web server, like gostfix with its default.
web_port() {
    port=$(sed -n '/^[[:space:]]*\[/q; s/^[[:space:]]*web_port[[:space:]]*[=:][[:space:]]*//p' /gostfix/data/main.ini | tail -n 1 | tr -d "\"'\`[:space:]")
    echo "${port:-65200}"
}

# gostfix takes the ports of SASL and LMTP from main.cf, too.
healthcheck() {
    ports="25 $(web_port)"
    if postconf -M 2>/dev/null | grep -Eq '^([^[:space:]]*:)?(submission|587)[[:space:]]+inet[[:space:]]'; then
        ports="$ports 587"
    fi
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
if [ "${1:-}" = "manage" ]; then
    case "${2:-}" in
    version | check-tls)
        shift
        exec /gostfix/bin/gostfixmanage "$@"
        ;;
    esac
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
        # As root: the directory may belong to somebody else, and a migration that
        # fails in the middle locks out every version.
        exec /gostfix/bin/gostfixmanage "$@"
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
if ! install_tls; then
    echo "The TLS certificate can't be installed. Run gostfixwizard again to create or replace it." >&2
    exit 1
fi

chown root:root /var/spool/postfix
chmod 0755 /var/spool/postfix

# Set before the services start: a signal must not get lost meanwhile.
postfix_pid=
gostfix_pid=
stop_all() {
    kill -TERM "$gostfix_pid" 2>/dev/null || true
    # It fails while postfix is still starting, "wait" would never return then.
    postfix stop 2>/dev/null || kill -TERM "$postfix_pid" 2>/dev/null || true
    wait "$gostfix_pid" 2>/dev/null || true
    wait "$postfix_pid" 2>/dev/null || true
}
trap 'stop_all; exit 0' TERM INT

postfix start-fg &
postfix_pid=$!
su-exec gostfix /gostfix/bin/gostfix &
gostfix_pid=$!

seconds=0
while kill -0 "$postfix_pid" 2>/dev/null && kill -0 "$gostfix_pid" 2>/dev/null; do
    # "wait" lets the trap run at once, a foreground sleep would delay it.
    sleep 5 &
    wait $! || true
    seconds=$((seconds + 5))
    if [ "$seconds" -ge 60 ]; then
        seconds=0
        if tls_changed; then
            if install_tls; then
                echo "TLS certificate changed, reloading"
                postfix reload || true
            else
                echo "The new TLS certificate can't be used yet, the old one stays" >&2
            fi
        fi
    fi
done

echo "postfix or gostfix has exited, stopping the container" >&2
stop_all
exit 1
