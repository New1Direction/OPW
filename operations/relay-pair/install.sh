#!/bin/bash
# Run from the integrity-checked, root-owned temporary staging directory.
set -euo pipefail
umask 022
test "$(id -u)" = 0
dest=/opt/weightlink-relay
units=/etc/systemd/system
services=(weightlink-relay.service weightlink-edge.service)
sha256sum -c SHA256SUMS >/dev/null
test "$(uname -m)" = x86_64
test -d /run/systemd/system

# This is a first-install tool. Refuse to replace or adopt another service.
if [[ -e "$dest" || -L "$dest" ]]; then
    if [[ -f "$dest/current/SHA256SUMS" ]] && cmp -s SHA256SUMS "$dest/current/SHA256SUMS" &&
       (cd "$dest/current" && sha256sum -c SHA256SUMS >/dev/null) &&
       cmp -s weightlink-relay.service "$units/weightlink-relay.service" &&
       cmp -s weightlink-edge.service "$units/weightlink-edge.service" &&
       systemctl is-enabled --quiet weightlink-relay.service &&
       systemctl is-enabled --quiet weightlink-edge.service &&
       systemctl is-active --quiet weightlink-relay.service &&
       systemctl is-active --quiet weightlink-edge.service; then
        echo "Already installed with matching files and active units."
        exit 0
    fi
    echo "Existing or incomplete installation. Inspect before making changes." >&2
    exit 1
fi
for unit in "${services[@]}"; do
    [[ ! -e "$units/$unit" && ! -L "$units/$unit" ]] || exit 1
    if systemctl cat "$unit" &>/dev/null; then echo "Unit already exists." >&2; exit 1; fi
done
[[ ! -e /var/lib/weightlink-edge && ! -L /var/lib/weightlink-edge ]] || { echo "Existing TLS state. Inspect first." >&2; exit 1; }
listeners="$(ss -H -ltn 'sport = :80 or sport = :443 or sport = :18981')"
[[ -z "$listeners" ]] || { echo "A required TCP port is occupied." >&2; exit 1; }
./caddy adapt --adapter caddyfile --config Caddyfile >/dev/null
mkdir -m 0755 "$dest"
rollback(){
    echo "Local install failed. Removing the new units. TLS state is preserved." >&2
    systemctl disable --now weightlink-edge.service weightlink-relay.service >/dev/null 2>&1 || true
    for unit in "${services[@]}"; do
        if cmp -s "$unit" "$units/$unit"; then rm -f "$units/$unit"; fi
    done
    systemctl daemon-reload || true
    mv "$dest" "$dest.failed.$(date +%s)" || true
}
trap rollback ERR
mkdir -m 0755 "$dest/current"
install -m 0755 weightlink caddy "$dest/current/"
install -m 0644 SHA256SUMS Caddyfile CADDY-LICENSE THIRD_PARTY.txt install.sh "${services[@]}" "$dest/current/"
for unit in "${services[@]}"; do install -m 0644 "$unit" "$units/$unit"; done
systemctl daemon-reload
systemctl enable --now "${services[@]}"
python3 - <<'PY'
import http.client, json, time
for _ in range(35):
    conn = http.client.HTTPConnection("127.0.0.1",18981,timeout=2)
    try:
        conn.request("GET","/healthz")
        r=conn.getresponse()
        if r.status==200 and json.loads(r.read(4096)).get("protocol")=="weightlink.h2.v2":
            break
    except (ValueError,OSError,http.client.HTTPException):
        pass
    finally:
        conn.close()
    time.sleep(1)
else:
    raise SystemExit("relay did not become ready")
PY
sleep 2
for unit in "${services[@]}"; do systemctl is-active --quiet "$unit"; done
trap - ERR
echo "Boot services enabled. Public TLS and routing still require the external check."
