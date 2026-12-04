#!/usr/bin/env bash
# Host firewall rules for the sandbox network (ARCHITECTURE.md §12,
# "Lateral movement"). Idempotent; run at boot by unpilot-firewall.service
# (installed by install.sh), after Docker has created the unpilot-sbx bridge.
#
#  - sandboxes may talk to the egress proxy (172.30.0.2) and nothing else on
#    their network: no sandbox-to-sandbox traffic
#  - sandboxes may not reach the host itself (sshd, anything on 0.0.0.0)
set -euo pipefail

BRIDGE=unpilot-sbx
PROXY=172.30.0.2

# Bridged (same-network) traffic only reaches iptables with br_netfilter.
modprobe br_netfilter
sysctl -q -w net.bridge.bridge-nf-call-iptables=1
sysctl -q -w net.bridge.bridge-nf-call-ip6tables=1

add() { # add <table-args...>: insert the rule unless it is already there
	iptables -C "$@" 2>/dev/null || iptables -I "$@"
}

iptables -N DOCKER-USER 2>/dev/null || true
add DOCKER-USER -i "$BRIDGE" -o "$BRIDGE" ! -s "$PROXY" ! -d "$PROXY" -j DROP
add INPUT -i "$BRIDGE" -j DROP
ip6tables -C INPUT -i "$BRIDGE" -j DROP 2>/dev/null || ip6tables -I INPUT -i "$BRIDGE" -j DROP

echo "sandbox firewall rules in place on $BRIDGE"
