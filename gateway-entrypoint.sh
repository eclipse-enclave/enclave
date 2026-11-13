#!/bin/sh
# Copyright (C) 2026 EclipseSource GmbH and others.
#
# This program and the accompanying materials are made available under the
# terms of the MIT License, which is available in the project root.
#
# SPDX-License-Identifier: MIT

set -eu

DNSMASQ_BIN="/usr/local/libexec/enclave/dnsmasq"
DNSMASQ_CONF="/etc/dnsmasq.d/enclave.conf"
ACTIVE_DOMAINS_FILE="/run/enclave-gateway/domains.txt"
IPSET_NAME="enclave_allowed"
# Addresses of the names request filters govern. dnsmasq adds them next to
# IPSET_NAME, and only the proxy may reach them, on TCP 80 and 443.
GOVERNED_IPSET_NAME="enclave_governed"
DNSMASQ_USER="dnsmasq"
PROXY_USER="gateway"
# The proxy listens on these loopback ports; keep them in sync with
# GatewayProxyHTTPPort and GatewayProxyHTTPSPort in internal/model.
PROXY_HTTP_PORT="15080"
PROXY_HTTPS_PORT="15443"
NAT_OUTPUT_CHAIN="ENCLAVE_OUTPUT"
NAT_PREROUTING_CHAIN="ENCLAVE_PREROUTING"
NAT_POSTROUTING_CHAIN="ENCLAVE_POSTROUTING"
NAT_READY="false"
DOCKER_DNS_IP="127.0.0.11"
PROXY_ENABLED="${PROXY_ENABLED:-true}"
NETWORK_LOG_FILE="${ENCLAVE_NETWORK_LOG_FILE:-}"
GATEWAY_CONFIG_DIR="${ENCLAVE_GATEWAY_CONFIG_DIR:-/etc/enclave-gateway-config}"
GATEWAY_CONFIG_DNSMASQ="$GATEWAY_CONFIG_DIR/dnsmasq.conf"
GATEWAY_CONFIG_DOMAINS="$GATEWAY_CONFIG_DIR/domains.txt"
GATEWAY_CONFIG_META="$GATEWAY_CONFIG_DIR/meta.json"
DNSMASQ_LOG_FILE=""
PROXY_LOG_FILE="/var/log/enclave/proxy.log"
DNS_AUDIT_LOG_FILE="/var/log/enclave/dns-audit.log"
# The host mounts a tmpfs here (GatewayProxyDataDir in internal/model), so the
# copies of credentials below never reach a container layer.
PROXY_DATA_DIR="/var/lib/enclave/proxy"
PROXY_READY_FILE="$PROXY_DATA_DIR/proxy.ready"

DNSMASQ_PID=""
PROXY_PID=""
DNS_AUDIT_PID=""
DNS_AUDIT_RESTARTS="0"
RELOAD_PENDING="0"
# The session's network mode, from the container environment. Restricted
# enforces the policy; unrestricted only observes. Anything unrecognised is
# restricted.
GATEWAY_MODE="restricted"

UNIQUE_RESOLVERS=""

log() {
    echo "[enclave-gateway] $*"
}

enclave_net_lib="${ENCLAVE_NET_LIB:-/usr/local/share/enclave/net.sh}"
if [ -r "$enclave_net_lib" ]; then
    # shellcheck disable=SC1090 # Runtime asset path can be overridden by tests.
    . "$enclave_net_lib"
fi

is_ipv4() {
    echo "$1" | grep -Eq '^[0-9]+(\.[0-9]+){3}$'
}

is_pid_running() {
    pid="$1"
    [ -n "$pid" ] || return 1
    kill -0 "$pid" >/dev/null 2>&1
}

stop_child_pid() {
    pid="$1"
    name="$2"

    if ! is_pid_running "$pid"; then
        return 0
    fi

    kill -TERM "$pid" >/dev/null 2>&1 || true

    attempts=0
    while [ "$attempts" -lt 10 ]; do
        if ! is_pid_running "$pid"; then
            wait "$pid" 2>/dev/null || true
            return 0
        fi
        attempts=$((attempts + 1))
        sleep 0.1
    done

    log "$name did not stop after TERM; sending KILL"
    kill -KILL "$pid" >/dev/null 2>&1 || true
    wait "$pid" 2>/dev/null || true
    return 0
}

wait_for_proxy_ready() {
    attempts=0
    while [ "$attempts" -lt 50 ]; do
        if ! is_pid_running "$PROXY_PID"; then
            log "Proxy failed to start"
            cat "$PROXY_LOG_FILE" >&2 || true
            return 1
        fi
        if [ -f "$PROXY_READY_FILE" ]; then
            return 0
        fi
        attempts=$((attempts + 1))
        sleep 0.1
    done

    log "Proxy readiness timed out"
    cat "$PROXY_LOG_FILE" >&2 || true
    return 1
}

normalize_proxy_enabled() {
    case "$PROXY_ENABLED" in
        0|false|disabled|off|no)
            PROXY_ENABLED="false"
            ;;
        *)
            PROXY_ENABLED="true"
            ;;
    esac
}

init_log_files() {
    mkdir -p /var/log/enclave /run/enclave-gateway

    if [ -n "$NETWORK_LOG_FILE" ]; then
        mkdir -p "$(dirname "$NETWORK_LOG_FILE")"
        touch "$NETWORK_LOG_FILE"
        # Proxy runs as an unprivileged user and appends to this bind-mounted path.
        chmod 666 "$NETWORK_LOG_FILE" 2>/dev/null || true
        DNSMASQ_LOG_FILE="/var/log/enclave/dnsmasq.log"
        touch "$DNSMASQ_LOG_FILE"
        chown "$DNSMASQ_USER:$DNSMASQ_USER" "$DNSMASQ_LOG_FILE" 2>/dev/null || true
    fi

    : > "$PROXY_LOG_FILE"
    chown "$PROXY_USER:$PROXY_USER" "$PROXY_LOG_FILE" 2>/dev/null || true
    : > "$DNS_AUDIT_LOG_FILE"
}

host_bundle_complete() {
    [ -f "$GATEWAY_CONFIG_DNSMASQ" ] || return 1
    [ -f "$GATEWAY_CONFIG_DOMAINS" ] || return 1
    [ -f "$GATEWAY_CONFIG_META" ] || return 1
    return 0
}

load_resolvers_from_conf() {
    conf_path="$1"
    parsed_resolvers=""

    while IFS= read -r raw_line || [ -n "$raw_line" ]; do
        line="${raw_line%%#*}"
        line=$(printf '%s' "$line" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
        [ -z "$line" ] && continue

        case "$line" in
            server=/*/*)
                resolver=$(echo "$line" | cut -d/ -f3)
                resolver=${resolver%%#*}
                resolver=${resolver%%:*}
                if is_ipv4 "$resolver"; then
                    parsed_resolvers="${parsed_resolvers}${parsed_resolvers:+
}$resolver"
                fi
                ;;
        esac
    done < "$conf_path"

    UNIQUE_RESOLVERS=""
    if [ -n "$parsed_resolvers" ]; then
        UNIQUE_RESOLVERS=$(printf '%s\n' "$parsed_resolvers" | sort -u)
    fi

    if [ -z "$UNIQUE_RESOLVERS" ]; then
        UNIQUE_RESOLVERS="1.1.1.1
8.8.8.8"
        log "No resolvers parsed from host bundle; falling back to 1.1.1.1 and 8.8.8.8"
    fi
}

copy_host_bundle() {
    target_dir="$1"
    cp "$GATEWAY_CONFIG_DNSMASQ" "$target_dir/dnsmasq.conf"
    cp "$GATEWAY_CONFIG_DOMAINS" "$target_dir/domains.txt"
    cp "$GATEWAY_CONFIG_META" "$target_dir/meta.json"
}

read_bundle_generation() {
    if [ ! -f "$GATEWAY_CONFIG_META" ]; then
        return 1
    fi
    generation=$(sed -n 's/.*"generation"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$GATEWAY_CONFIG_META" | head -n 1)
    [ -n "$generation" ] || return 1
    printf '%s\n' "$generation"
}

# read_gateway_mode takes the mode from the environment the host set when it
# created the container, never from the bundle on the host, and passes the
# normalised value on to the proxy.
read_gateway_mode() {
    case "${ENCLAVE_GATEWAY_NETWORK_MODE:-}" in
        unrestricted) GATEWAY_MODE="unrestricted" ;;
        *) GATEWAY_MODE="restricted" ;;
    esac
    ENCLAVE_GATEWAY_NETWORK_MODE="$GATEWAY_MODE"
    export ENCLAVE_GATEWAY_NETWORK_MODE
}

gateway_observes_only() {
    [ "$GATEWAY_MODE" = "unrestricted" ]
}

ensure_local_resolver() {
    if command -v enclave_ensure_local_resolver >/dev/null 2>&1; then
        enclave_ensure_local_resolver
        return
    fi
    if ! printf "nameserver 127.0.0.1\n" > /etc/resolv.conf 2>/dev/null; then
        log "Unable to update /etc/resolv.conf; DNS enforcement may be incomplete"
    fi
}

validate_dnsmasq_conf() {
    conf_path="$1"
    if validation_output=$("$DNSMASQ_BIN" --test --conf-file="$conf_path" 2>&1); then
        return 0
    fi
    log "dnsmasq config validation failed"
    if [ -n "$validation_output" ]; then
        printf '%s\n' "$validation_output" | sed '/./,$!d' >&2
    fi
    return 1
}

render_and_validate_bundle() {
    target_dir="$1"

    if ! host_bundle_complete; then
        log "Host gateway bundle is incomplete in $GATEWAY_CONFIG_DIR"
        return 1
    fi

    log "Using host-managed gateway config bundle from $GATEWAY_CONFIG_DIR"
    copy_host_bundle "$target_dir"
    validate_dnsmasq_conf "$target_dir/dnsmasq.conf" || return 1
    load_resolvers_from_conf "$target_dir/dnsmasq.conf"

    return 0
}

install_bundle() {
    target_dir="$1"
    mv "$target_dir/dnsmasq.conf" "$DNSMASQ_CONF"
    mv "$target_dir/domains.txt" "$ACTIVE_DOMAINS_FILE"
}

restore_bundle() {
    rollback_dir="$1"
    if [ -f "$rollback_dir/dnsmasq.conf" ]; then
        cp "$rollback_dir/dnsmasq.conf" "$DNSMASQ_CONF"
    fi
    if [ -f "$rollback_dir/domains.txt" ]; then
        cp "$rollback_dir/domains.txt" "$ACTIVE_DOMAINS_FILE"
    fi
    if [ -f "$DNSMASQ_CONF" ]; then
        load_resolvers_from_conf "$DNSMASQ_CONF"
    fi
}

# filters_active reports whether the session selected request filters.
filters_active() {
    [ -n "${ENCLAVE_FILTER_DIR:-}" ]
}

create_ipset() {
    ipset create "$IPSET_NAME" hash:net -exist
    ipset flush "$IPSET_NAME"
    if filters_active; then
        ipset create "$GOVERNED_IPSET_NAME" hash:net -exist
        ipset flush "$GOVERNED_IPSET_NAME"
    fi
}

# swap_empty_ipset replaces the named set with an empty one, so the reloaded
# dnsmasq repopulates it from fresh answers only.
swap_empty_ipset() {
    set_name="$1"
    tmp_set="${set_name}_reload"
    ipset destroy "$tmp_set" >/dev/null 2>&1 || true

    if ! ipset create "$tmp_set" hash:net; then
        log "failed to create temporary ipset $tmp_set"
        return 1
    fi

    if ! ipset swap "$tmp_set" "$set_name"; then
        log "failed to swap ipset $tmp_set -> $set_name"
        ipset destroy "$tmp_set" >/dev/null 2>&1 || true
        return 1
    fi

    ipset destroy "$tmp_set" >/dev/null 2>&1 || true
    return 0
}

atomic_swap_ipset() {
    swap_empty_ipset "$IPSET_NAME" || return 1
    if filters_active; then
        swap_empty_ipset "$GOVERNED_IPSET_NAME" || return 1
    fi
    return 0
}

# setup_loopback_forwarding makes listeners on 127.0.0.1 reachable through
# published ports. Forwarded connections arriving over the bridge (Docker) are
# redirected in ENCLAVE_PREROUTING. With "local", connections generated inside
# the namespace to the gateway's own address (rootless podman's port forwarder)
# are redirected in ENCLAVE_OUTPUT as well.
#
# Callers run this before setup_kernel_network/enable_route_localnet, so the
# DNAT-vs-socat choice depends on the namespace's initial route_localnet.
setup_loopback_forwarding() {
    if [ -z "${ENCLAVE_LOOPBACK_PORTS:-}" ]; then
        return
    fi
    redirect_local="false"
    [ "${1:-}" = "local" ] && redirect_local="true"

    route_localnet="0"
    if command -v sysctl >/dev/null 2>&1; then
        route_localnet=$(sysctl -n net.ipv4.conf.all.route_localnet 2>/dev/null || echo "0")
    fi

    force_socat="false"
    if [ "$route_localnet" != "1" ]; then
        force_socat="true"
        log "route_localnet disabled; using socat for loopback ports"
    fi

    start_loopback_proxy() {
        port="$1"
        if ! command -v socat >/dev/null 2>&1; then
            log "socat unavailable; loopback redirect disabled for port $port"
            return
        fi
        if ! command -v enclave_resolve_bind_ip >/dev/null 2>&1 || ! command -v enclave_start_socat_loopback_proxy >/dev/null 2>&1; then
            log "network helper unavailable; loopback redirect disabled for port $port"
            return
        fi
        bind_ip=$(enclave_resolve_bind_ip || true)
        if [ -z "$bind_ip" ]; then
            log "Unable to determine container IP; loopback redirect disabled for port $port"
            return
        fi
        enclave_start_socat_loopback_proxy "$port" "$bind_ip"
        log "Loopback proxy (socat) enabled on port $port"
    }

    loopback_ports=$(printf '%s' "$ENCLAVE_LOOPBACK_PORTS" | tr ',' '\n')
    if [ -z "$loopback_ports" ]; then
        return
    fi

    local_ip=""
    if [ "$redirect_local" = "true" ] && [ "$force_socat" = "false" ]; then
        if command -v enclave_resolve_bind_ip >/dev/null 2>&1; then
            local_ip=$(enclave_resolve_bind_ip || true)
        fi
        case "$local_ip" in
            *[!0-9.]*|"") local_ip="" ;;
        esac
    fi

    redirect_local_connections() {
        port="$1"
        if [ -z "$local_ip" ]; then
            log "Unable to determine gateway IPv4 address; using socat fallback for local connections to port $port"
            return 1
        fi
        if ! iptables -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp -d "$local_ip" --dport "$port" -j DNAT --to-destination 127.0.0.1:"$port" >/dev/null 2>&1; then
            log "Failed to add local loopback redirect for port $port; using socat fallback"
            return 1
        fi
    }

    while IFS= read -r port; do
        [ -z "$port" ] && continue
        if [ "$force_socat" = "true" ]; then
            start_loopback_proxy "$port"
            continue
        fi
        if [ "$NAT_READY" = "true" ]; then
            if iptables -t nat -A "$NAT_PREROUTING_CHAIN" -p tcp --dport "$port" -j DNAT --to-destination 127.0.0.1:"$port" >/dev/null 2>&1; then
                log "DNAT port $port to loopback listener"
                if [ "$redirect_local" = "true" ] && ! redirect_local_connections "$port"; then
                    start_loopback_proxy "$port"
                fi
            else
                log "Failed to add loopback redirect for port $port; using socat fallback"
                start_loopback_proxy "$port"
            fi
        else
            log "NAT unavailable; using socat fallback for port $port"
            start_loopback_proxy "$port"
        fi
    done <<EOF_LOOPBACK
$loopback_ports
EOF_LOOPBACK
}

setup_ide_bridge() {
    if [ -z "${ENCLAVE_IDE_BRIDGE_PORTS:-}" ]; then
        return
    fi

    if ! command -v enclave_resolve_docker_host_ipv4 >/dev/null 2>&1; then
        log "IDE bridge: network helper unavailable; disabled"
        return
    fi

    ide_host_ip=$(enclave_resolve_docker_host_ipv4 || true)
    if [ -z "$ide_host_ip" ]; then
        log "IDE bridge: cannot resolve host.docker.internal; disabled"
        return
    fi

    ide_ports=$(printf '%s' "$ENCLAVE_IDE_BRIDGE_PORTS" | tr ',' '\n')
    while IFS= read -r port; do
        [ -z "$port" ] && continue
        if iptables -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp -d 127.0.0.1 --dport "$port" \
            -j DNAT --to-destination "${ide_host_ip}:${port}" 2>/dev/null && \
            iptables -t nat -A "$NAT_POSTROUTING_CHAIN" -p tcp -d "$ide_host_ip" --dport "$port" \
            -j MASQUERADE 2>/dev/null && \
            iptables -A OUTPUT -p tcp -d "$ide_host_ip" --dport "$port" -j ACCEPT; then
            log "IDE bridge: port $port -> ${ide_host_ip}:${port}"
        else
            log "IDE bridge: failed DNAT for port $port"
        fi
    done <<EOF_IDE
$ide_ports
EOF_IDE
}

setup_input_firewall() {
    firewall="$1"
    # Set the policy before flushing so reloads never admit new peer traffic.
    "$firewall" -P INPUT DROP || return 1
    "$firewall" -F INPUT || return 1
    "$firewall" -A INPUT -i lo -j ACCEPT || return 1
    "$firewall" -A INPUT -m state --state ESTABLISHED,RELATED -j ACCEPT || return 1

    published_ports=$(printf '%s' "${ENCLAVE_GATEWAY_PUBLISHED_PORTS:-}" | tr ',' '\n')
    while IFS= read -r published; do
        [ -z "$published" ] && continue
        port=${published%/*}
        protocol=${published##*/}
        case "$protocol" in
            tcp|udp) ;;
            *) log "Invalid published port protocol: $published"; return 1 ;;
        esac
        case "$port" in
            ''|*[!0-9]*) log "Invalid published port: $published"; return 1 ;;
        esac
        if ! [ "$port" -ge 1 ] || ! [ "$port" -le 65535 ]; then
            log "Published port out of range: $published"
            return 1
        fi
        "$firewall" -A INPUT -p "$protocol" --dport "$port" -j ACCEPT || return 1
    done <<EOF_PUBLISHED
$published_ports
EOF_PUBLISHED
}

# setup_firewall installs the restricted egress policy. It runs at startup and
# on every reload, so the order is what keeps a reload safe: OUTPUT drops all
# new connections from the flush until the end, and governed addresses are
# rejected before the allowlist accepts them.
setup_firewall() {
    setup_input_firewall iptables || return 1
    iptables -P OUTPUT DROP || return 1
    iptables -F OUTPUT || return 1

    owner_supported="true"
    if ! iptables -m owner -h >/dev/null 2>&1; then
        owner_supported="false"
        log "Owner match unavailable; the session can query upstream resolvers and Docker's embedded DNS directly, bypassing the allowlist"
    fi
    dns_uid=$(id -u "$DNSMASQ_USER")

    iptables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT || return 1
    # Docker's embedded DNS answers on loopback and resolves any name; only
    # dnsmasq may use it, or the session could bypass the allowlist.
    if [ "$owner_supported" = "true" ]; then
        iptables -A OUTPUT -d "$DOCKER_DNS_IP" -m owner ! --uid-owner "$dns_uid" -j DROP || return 1
    fi
    iptables -A OUTPUT -o lo -j ACCEPT || return 1

    iptables -A OUTPUT -p udp --dport 53 -d 127.0.0.1 -j ACCEPT
    iptables -A OUTPUT -p tcp --dport 53 -d 127.0.0.1 -j ACCEPT

    reset_nat_chains || true
    setup_loopback_forwarding

    while IFS= read -r resolver; do
        [ -z "$resolver" ] && continue
        if [ "$owner_supported" = "true" ]; then
            iptables -A OUTPUT -p udp --dport 53 -d "$resolver" -m owner --uid-owner "$dns_uid" -j ACCEPT
            iptables -A OUTPUT -p tcp --dport 53 -d "$resolver" -m owner --uid-owner "$dns_uid" -j ACCEPT
        else
            iptables -A OUTPUT -p udp --dport 53 -d "$resolver" -j ACCEPT
            iptables -A OUTPUT -p tcp --dport 53 -d "$resolver" -j ACCEPT
        fi
    done <<EOF_RESOLVERS
$UNIQUE_RESOLVERS
EOF_RESOLVERS

    # The redirects go in before allowlisted destinations are accepted, so web
    # traffic never leaves directly while a reload rebuilds them.
    if [ "$PROXY_ENABLED" = "true" ]; then
        setup_proxy_redirects || return 1
        if filters_active; then
            reject_ungoverned_egress "$proxy_uid" || return 1
        fi
    elif filters_active; then
        log "Request filters need the proxy, aborting"
        return 1
    fi

    iptables -A OUTPUT -m set --match-set "$IPSET_NAME" dst -j ACCEPT
    setup_ide_bridge
}

setup_proxy_redirects() {
    if [ "$owner_supported" != "true" ]; then
        log "Owner match unavailable; cannot safely enable proxy"
        return 1
    fi

    proxy_uid=$(id -u "$PROXY_USER")

    iptables -A OUTPUT -p tcp --dport "$PROXY_HTTP_PORT" -m addrtype --dst-type LOCAL -j ACCEPT
    iptables -A OUTPUT -p tcp --dport "$PROXY_HTTPS_PORT" -m addrtype --dst-type LOCAL -j ACCEPT

    if ! {
        [ "$NAT_READY" = "true" ] &&
        iptables -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp --dport 80 -m owner --uid-owner "$proxy_uid" -j RETURN &&
        iptables -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp --dport 443 -m owner --uid-owner "$proxy_uid" -j RETURN &&
        web_redirect iptables -A 80 &&
        web_redirect iptables -A 443
    }; then
        log "Cannot configure transparent proxy NAT rules"
        return 1
    fi

    log "Transparent proxy NAT rules configured"
}

# reject_ungoverned_egress closes every path to a governed address but the
# proxy's own TCP 80 and 443 connections. The session's web traffic reaches
# the proxy through the redirects, so this rejects what would bypass the
# filter: other ports, UDP such as HTTP/3, and anything not redirected.
reject_ungoverned_egress() {
    proxy_uid="$1"
    for port in 80 443; do
        iptables -A OUTPUT -p tcp --dport "$port" -m set --match-set "$GOVERNED_IPSET_NAME" dst \
            -m owner --uid-owner "$proxy_uid" -j ACCEPT || return 1
    done
    if iptables -A OUTPUT -m set --match-set "$GOVERNED_IPSET_NAME" dst -j REJECT; then
        return 0
    fi
    log "REJECT target unavailable, dropping traffic to governed addresses instead"
    iptables -A OUTPUT -m set --match-set "$GOVERNED_IPSET_NAME" dst -j DROP
}

enable_route_localnet() {
    if [ -d /proc/sys/net/ipv4/conf/all ]; then
        sysctl -w net.ipv4.conf.all.route_localnet=1 >/dev/null 2>&1 || true
    fi
    if [ -d /proc/sys/net/ipv4/conf/eth0 ]; then
        sysctl -w net.ipv4.conf.eth0.route_localnet=1 >/dev/null 2>&1 || true
    fi
}

setup_kernel_network() {
    enable_route_localnet

    if command -v sysctl >/dev/null 2>&1; then
        sysctl -w net.ipv6.conf.all.disable_ipv6=1 >/dev/null 2>&1 || true
        sysctl -w net.ipv6.conf.default.disable_ipv6=1 >/dev/null 2>&1 || true
    fi
    if command -v ip6tables >/dev/null 2>&1; then
        setup_input_firewall ip6tables || return 1
        ip6tables -P OUTPUT DROP || return 1
        ip6tables -F OUTPUT || return 1
        ip6tables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT || return 1
        ip6tables -A OUTPUT -o lo -j ACCEPT || return 1
    fi
}

# web_redirect adds (-A), deletes (-D) or checks (-C) the nat rule that sends
# the session's TCP traffic on a web port to the proxy listening for it.
web_redirect() {
    firewall="$1"
    action="$2"
    port="$3"
    case "$port" in
        80) proxy_port="$PROXY_HTTP_PORT" ;;
        443) proxy_port="$PROXY_HTTPS_PORT" ;;
        *) return 1 ;;
    esac
    "$firewall" -t nat "$action" "$NAT_OUTPUT_CHAIN" -p tcp --dport "$port" -j REDIRECT --to-ports "$proxy_port"
}

# reset_nat_chains creates the IPv4 nat chains that hold this script's rules,
# or empties them on a reload, and jumps to each from its built-in chain once.
# Flushing the built-in chains instead would drop Docker's embedded DNS rules,
# which a gateway forwarding to 127.0.0.11 depends on.
# NAT_READY records whether the IPv4 chains are usable.
reset_nat_chains() {
    if reset_nat_chain iptables OUTPUT "$NAT_OUTPUT_CHAIN" &&
        reset_nat_chain iptables PREROUTING "$NAT_PREROUTING_CHAIN" &&
        reset_nat_chain iptables POSTROUTING "$NAT_POSTROUTING_CHAIN"; then
        NAT_READY="true"
        return 0
    fi
    NAT_READY="false"
    log "NAT table unavailable"
    return 1
}

reset_nat_chain() {
    firewall="$1"
    builtin="$2"
    own="$3"
    if "$firewall" -t nat -N "$own" 2>/dev/null; then
        "$firewall" -t nat -A "$builtin" -j "$own"
        return
    fi
    "$firewall" -t nat -F "$own" || return 1
    "$firewall" -t nat -C "$builtin" -j "$own" 2>/dev/null ||
        "$firewall" -t nat -A "$builtin" -j "$own"
}

# redirect_web_traffic_to_proxy sends the session's TCP 80/443 through the
# proxy so it can be logged. The proxy's own connections and connections to
# local addresses keep their destination.
redirect_web_traffic_to_proxy() {
    firewall="$1"
    proxy_uid="$2"
    for port in 80 443; do
        "$firewall" -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp --dport "$port" -m owner --uid-owner "$proxy_uid" -j RETURN || return 1
        "$firewall" -t nat -A "$NAT_OUTPUT_CHAIN" -p tcp --dport "$port" -m addrtype --dst-type LOCAL -j RETURN || return 1
    done
    web_redirect "$firewall" -A 80 || return 1
    web_redirect "$firewall" -A 443 || return 1
}

# stop_redirecting_web_traffic removes the redirects to the proxy. A redirect
# that was never installed, such as IPv6 NAT that never came up, is not an
# error; one that is still in place afterwards is, because it points at a dead
# proxy. The RETURN rules stay: without a redirect after them they do nothing.
stop_redirecting_web_traffic() {
    removed="true"
    for firewall in iptables ip6tables; do
        command -v "$firewall" >/dev/null 2>&1 || continue
        for port in 80 443; do
            web_redirect "$firewall" -D "$port" >/dev/null 2>&1 && continue
            if web_redirect "$firewall" -C "$port" >/dev/null 2>&1; then
                log "Failed to remove $firewall redirect for port $port"
                removed="false"
            fi
        done
    done
    [ "$removed" = "true" ]
}

# fail_open_without_proxy keeps an unrestricted session online when its proxy
# dies: the gateway stays up because the session shares its network namespace,
# and web traffic goes direct instead of being logged.
fail_open_without_proxy() {
    log "Proxy exited unexpectedly; removing HTTP/HTTPS redirects (fail open, see $PROXY_LOG_FILE)"
    if stop_redirecting_web_traffic; then
        log "Gateway degraded: traffic on ports 80 and 443 is no longer logged"
    else
        log "Gateway degraded: some HTTP/HTTPS traffic still goes to the stopped proxy and will fail"
    fi
    PROXY_ENABLED="false"
    PROXY_PID=""
}

# setup_observing_network prepares an unrestricted gateway: it forwards the
# same ports as a restricted one and routes web traffic through the proxy, but
# installs no filters, leaves IPv6 enabled and does not take over DNS.
setup_observing_network() {
    reset_nat_chains || true
    setup_loopback_forwarding local
    enable_route_localnet

    if [ "$PROXY_ENABLED" = "true" ]; then
        if ! iptables -m owner -h >/dev/null 2>&1; then
            log "Owner match unavailable; cannot safely enable proxy"
            return 1
        fi
        proxy_uid=$(id -u "$PROXY_USER")
        redirect_web_traffic_to_proxy iptables "$proxy_uid" || return 1
        if command -v ip6tables >/dev/null 2>&1 && ! {
            reset_nat_chain ip6tables OUTPUT "$NAT_OUTPUT_CHAIN" &&
                redirect_web_traffic_to_proxy ip6tables "$proxy_uid"
        }; then
            log "IPv6 NAT unavailable; IPv6 HTTP/HTTPS traffic is not logged"
        fi
        log "Transparent proxy NAT rules configured (observing only)"
    fi

    setup_ide_bridge
}

enforce_fail_closed_lockdown() {
    # Keep the shared network namespace fail-closed even if gateway processes
    # crash or reload validation fails before the main container exits.
    iptables -P INPUT DROP || true
    iptables -F INPUT || true
    iptables -P OUTPUT DROP || true
    iptables -F OUTPUT || true

    if command -v ip6tables >/dev/null 2>&1; then
        ip6tables -P INPUT DROP || true
        ip6tables -F INPUT || true
        ip6tables -P OUTPUT DROP || true
        ip6tables -F OUTPUT || true
    fi
}

prepare_proxy_runtime_data() {
    if [ "$PROXY_ENABLED" != "true" ]; then
        return 0
    fi
    if ! command -v enclave-gateway-proxy >/dev/null 2>&1; then
        log "Proxy binary not found; aborting"
        return 1
    fi

    proxy_data="$PROXY_DATA_DIR"
    mkdir -p "$proxy_data"

    if ! prepare_proxy_filters "$proxy_data"; then
        return 1
    fi

    secret_release_file="${ENCLAVE_SECRET_RELEASE_FILE:-${ENCLAVE_SECRET_INJECTION_FILE:-}}"
    if [ -n "$secret_release_file" ]; then
        if [ ! -f "$secret_release_file" ]; then
            log "Secret release file missing: $secret_release_file"
            return 1
        fi
        cp "$secret_release_file" "$proxy_data/secret-releases.json"
        chown "$PROXY_USER:$PROXY_USER" "$proxy_data/secret-releases.json"
        chmod 600 "$proxy_data/secret-releases.json"
        ENCLAVE_SECRET_RELEASE_FILE="$proxy_data/secret-releases.json"
        export ENCLAVE_SECRET_RELEASE_FILE
    fi

    tls_root="${ENCLAVE_GATEWAY_TLS_ROOT:-${ENCLAVE_TLS_ROOT:-}}"
    if [ -n "$tls_root" ]; then
        proxy_tls="$proxy_data/tls"
        mkdir -p "$proxy_tls"
        [ -f "${tls_root}/ca.crt" ] && cp "${tls_root}/ca.crt" "$proxy_tls/"
        [ -f "${tls_root}/ca.key" ] && cp "${tls_root}/ca.key" "$proxy_tls/"
        # The proxy creates its container-private leaf cache under this TLS root.
        chown "$PROXY_USER:$PROXY_USER" "$proxy_data" "$proxy_tls" 2>/dev/null || true
        chown "$PROXY_USER:$PROXY_USER" "$proxy_tls/ca.crt" "$proxy_tls/ca.key" 2>/dev/null || true
        chmod 600 "$proxy_tls/ca.key" 2>/dev/null || true
        ENCLAVE_GATEWAY_TLS_ROOT="$proxy_tls"
        ENCLAVE_TLS_ROOT="$proxy_tls"
        export ENCLAVE_GATEWAY_TLS_ROOT ENCLAVE_TLS_ROOT
    fi

    export ENCLAVE_GATEWAY_CONFIG_DIR=/run/enclave-gateway
    return 0
}

# prepare_proxy_filters copies the request filters the host mounted into the
# proxy's private data dir: owned by the proxy user, files 0600. They hold real
# credentials. A filter dir that is set but unusable fails the start, so the
# gateway never runs without a filter the session selected.
prepare_proxy_filters() {
    proxy_data="$1"
    filter_src="${ENCLAVE_FILTER_DIR:-}"
    if [ -z "$filter_src" ]; then
        return 0
    fi
    if [ "$PROXY_ENABLED" != "true" ]; then
        log "Request filters need the proxy, aborting"
        return 1
    fi
    if [ ! -d "$filter_src" ] || [ -L "$filter_src" ]; then
        log "Request filter directory missing: $filter_src"
        return 1
    fi
    filter_dst="$proxy_data/filters"
    rm -rf "$filter_dst"
    if ! mkdir -m 700 "$filter_dst"; then
        log "Cannot create $filter_dst"
        return 1
    fi
    filter_count=0
    for filter_file in "$filter_src"/* "$filter_src"/.[!.]* "$filter_src"/..?*; do
        if [ ! -e "$filter_file" ] && [ ! -L "$filter_file" ]; then
            continue
        fi
        filter_name=$(basename "$filter_file")
        case "$filter_name" in
            *.policy.json|*.credential.json) ;;
            *)
                log "Unexpected entry in request filter directory: $filter_name"
                return 1
                ;;
        esac
        if [ ! -f "$filter_file" ] || [ -L "$filter_file" ]; then
            log "Request filter file is not a regular file: $filter_name"
            return 1
        fi
        if ! cp "$filter_file" "$filter_dst/$filter_name" || ! chmod 600 "$filter_dst/$filter_name"; then
            log "Cannot copy request filter file $filter_name"
            return 1
        fi
        filter_count=$((filter_count + 1))
    done
    if [ "$filter_count" -eq 0 ]; then
        log "Request filter directory is empty: $filter_src"
        return 1
    fi
    if ! chown -R "$PROXY_USER:$PROXY_USER" "$filter_dst"; then
        log "Cannot hand request filters to $PROXY_USER"
        return 1
    fi
    ENCLAVE_FILTER_DIR="$filter_dst"
    export ENCLAVE_FILTER_DIR
    log "Loaded $filter_count request filter files"
    return 0
}

start_proxy() {
    if [ "$PROXY_ENABLED" != "true" ]; then
        return 0
    fi

    log "Starting transparent proxy"
    rm -f "$PROXY_READY_FILE"
    su-exec "$PROXY_USER:$PROXY_USER" env ENCLAVE_GATEWAY_PROXY_READY_FILE="$PROXY_READY_FILE" enclave-gateway-proxy >>"$PROXY_LOG_FILE" 2>&1 &
    PROXY_PID="$!"
    wait_for_proxy_ready
}

start_dnsmasq() {
    log "Starting dnsmasq"
    if [ -n "$DNSMASQ_LOG_FILE" ]; then
        su-exec "$DNSMASQ_USER:$DNSMASQ_USER" "$DNSMASQ_BIN" --keep-in-foreground --conf-file="$DNSMASQ_CONF" --log-queries --log-facility="$DNSMASQ_LOG_FILE" &
    else
        su-exec "$DNSMASQ_USER:$DNSMASQ_USER" "$DNSMASQ_BIN" --keep-in-foreground --conf-file="$DNSMASQ_CONF" &
    fi
    DNSMASQ_PID="$!"
}

# The translator writes JSONL audit events, so the network log stays valid
# JSONL and DNS denials are machine readable. It runs whether or not the proxy
# is enabled, because DNS denials must be recorded either way.
start_dns_audit() {
    if [ -z "$DNSMASQ_LOG_FILE" ]; then
        return
    fi

    log "Starting DNS audit translator"
    # Unprivileged like the other long-lived children: it only reads the dnsmasq
    # log and appends to the world-writable network log.
    su-exec "$PROXY_USER:$PROXY_USER" enclave-gateway-proxy -dns-audit "$DNSMASQ_LOG_FILE" >>"$DNS_AUDIT_LOG_FILE" 2>&1 &
    DNS_AUDIT_PID="$!"
}

reload_children() {
    if [ "$PROXY_ENABLED" = "true" ] && ! is_pid_running "$PROXY_PID"; then
        log "Cannot reload: proxy process is not running"
        return 1
    fi

    if is_pid_running "$DNSMASQ_PID"; then
        stop_child_pid "$DNSMASQ_PID" "dnsmasq"
    fi
    start_dnsmasq
    if ! is_pid_running "$DNSMASQ_PID"; then
        log "dnsmasq failed to restart"
        return 1
    fi

    if [ "$PROXY_ENABLED" = "true" ]; then
        reload_proxy || return 1
    fi

    return 0
}

# reload_proxy has the running proxy read the installed allowlist again in
# place. It also closes the connections it holds, as a restart would, but
# keeps its memory: request filter quotas must last the whole session.
reload_proxy() {
    if ! is_pid_running "$PROXY_PID"; then
        log "Cannot reload: proxy process is not running"
        return 1
    fi
    rm -f "$PROXY_READY_FILE"
    if ! kill -HUP "$PROXY_PID"; then
        log "Cannot signal the proxy to reload"
        return 1
    fi
    wait_for_proxy_ready
}

reload_gateway() {
    generation=$(read_bundle_generation || true)
    if [ -z "$generation" ]; then
        log "Reload requested but generation is missing in $GATEWAY_CONFIG_META"
        return 1
    fi
    log "Reload requested (generation=$generation)"

    tmp_dir=$(mktemp -d /tmp/enclave-gateway-reload.XXXXXX)
    rollback_dir="$tmp_dir/rollback"
    mkdir -p "$rollback_dir"

    if [ -f "$DNSMASQ_CONF" ]; then
        cp "$DNSMASQ_CONF" "$rollback_dir/dnsmasq.conf"
    fi
    if [ -f "$ACTIVE_DOMAINS_FILE" ]; then
        cp "$ACTIVE_DOMAINS_FILE" "$rollback_dir/domains.txt"
    fi

    if ! render_and_validate_bundle "$tmp_dir"; then
        rm -rf "$tmp_dir"
        log "Reload validation failed (generation=$generation)"
        return 1
    fi

    if ! install_bundle "$tmp_dir"; then
        restore_bundle "$rollback_dir"
        rm -rf "$tmp_dir"
        log "Reload apply failed (generation=$generation)"
        return 1
    fi

    if ! atomic_swap_ipset; then
        restore_bundle "$rollback_dir"
        rm -rf "$tmp_dir"
        log "Reload ipset swap failed (generation=$generation)"
        return 1
    fi

    if ! setup_firewall; then
        restore_bundle "$rollback_dir"
        reload_children >/dev/null 2>&1 || true
        rm -rf "$tmp_dir"
        log "Reload apply failed (generation=$generation)"
        return 1
    fi

    if ! reload_children; then
        restore_bundle "$rollback_dir"
        reload_children >/dev/null 2>&1 || true
        rm -rf "$tmp_dir"
        log "Reload process restart failed (generation=$generation)"
        return 1
    fi

    rm -rf "$tmp_dir"
    log "Reload completed (generation=$generation)"
    return 0
}

shutdown_gateway() {
    code="$1"
    reason="$2"

    trap - HUP TERM INT
    log "$reason"

    if [ "$code" -ne 0 ] && ! gateway_observes_only; then
        enforce_fail_closed_lockdown
    fi

    # dnsmasq stops before the DNS audit translator, so the translator's last
    # read sees every query dnsmasq logged.
    if is_pid_running "$DNSMASQ_PID"; then
        stop_child_pid "$DNSMASQ_PID" "dnsmasq"
    fi

    if is_pid_running "$DNS_AUDIT_PID"; then
        stop_child_pid "$DNS_AUDIT_PID" "dns-audit"
    fi

    if is_pid_running "$PROXY_PID"; then
        stop_child_pid "$PROXY_PID" "proxy"
    fi

    exit "$code"
}

on_hup() {
    RELOAD_PENDING="1"
}

on_term() {
    shutdown_gateway 0 "Shutdown signal received"
}

monitor_tick() {
    if [ "$RELOAD_PENDING" = "1" ]; then
        RELOAD_PENDING="0"
        if gateway_observes_only; then
            log "Reload ignored: an unrestricted gateway has no policy to apply"
        elif ! reload_gateway; then
            shutdown_gateway 1 "Reload failed; shutting down gateway (fail-closed)"
        fi
    fi

    if ! gateway_observes_only && ! is_pid_running "$DNSMASQ_PID"; then
        shutdown_gateway 1 "dnsmasq exited unexpectedly"
    fi

    if [ "$PROXY_ENABLED" = "true" ] && ! is_pid_running "$PROXY_PID"; then
        if gateway_observes_only; then
            fail_open_without_proxy
        else
            shutdown_gateway 1 "proxy exited unexpectedly"
        fi
    fi

    # Auditing is not an enforcement path, so a dead translator must not
    # take egress down with it. Restart it a bounded number of times, then
    # say plainly that DNS events are no longer recorded.
    if [ -n "$DNS_AUDIT_PID" ] && ! is_pid_running "$DNS_AUDIT_PID"; then
        if [ "$DNS_AUDIT_RESTARTS" -lt 3 ]; then
            DNS_AUDIT_RESTARTS=$((DNS_AUDIT_RESTARTS + 1))
            log "DNS audit translator exited; restarting (attempt $DNS_AUDIT_RESTARTS)"
            start_dns_audit
        else
            log "DNS audit translator keeps exiting; DNS denials are no longer recorded (see $DNS_AUDIT_LOG_FILE)"
            DNS_AUDIT_PID=""
        fi
    fi
}

monitor_loop() {
    while :; do
        monitor_tick
        sleep 0.1
    done
}

# main_observing runs an unrestricted gateway: the proxy logs web traffic and
# nothing else changes, so neither dnsmasq nor the DNS audit runs.
main_observing() {
    log "Network mode unrestricted: logging HTTP/HTTPS on ports 80 and 443 without filtering"
    if ! setup_observing_network; then
        exit 1
    fi
    if ! prepare_proxy_runtime_data; then
        exit 1
    fi
    if ! start_proxy; then
        exit 1
    fi

    log "Gateway ready"
    monitor_loop
}

main() {
    trap on_hup HUP
    trap on_term TERM INT

    normalize_proxy_enabled
    init_log_files
    read_gateway_mode
    if gateway_observes_only; then
        main_observing
        return
    fi
    ensure_local_resolver

    tmp_dir=$(mktemp -d /tmp/enclave-gateway-init.XXXXXX)
    if ! render_and_validate_bundle "$tmp_dir"; then
        rm -rf "$tmp_dir"
        exit 1
    fi
    install_bundle "$tmp_dir"
    rm -rf "$tmp_dir"

    startup_generation=$(read_bundle_generation || true)
    if [ -n "$startup_generation" ]; then
        log "Loaded gateway bundle generation=$startup_generation"
    fi

    create_ipset
    if ! setup_firewall; then
        exit 1
    fi
    setup_kernel_network

    if ! prepare_proxy_runtime_data; then
        exit 1
    fi
    if ! start_proxy; then
        exit 1
    fi
    start_dnsmasq
    start_dns_audit

    log "Gateway ready"
    monitor_loop
}

main "$@"
