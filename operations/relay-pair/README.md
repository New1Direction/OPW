# Weightlink · two-host relay kit

This kit prepares two relay hosts. It was tested in two isolated Debian 12 guests. It includes no hosting, domain, model or live inference provider. Preparing archives makes no changes to infrastructure.

## What each machine runs

| Service | Endpoint and role |
| --- | --- |
| `weightlink-edge.service` | [Caddy](https://github.com/caddyserver/caddy/releases/tag/v2.11.9) on TCP 80/443 manages TLS. HTTPS provides `GET /relay-id`, `GET /healthz` and the binary WebSocket upgrade on `/weightlink/v2/socket`. Other application paths are rejected. |
| `weightlink-relay.service` | The release Linux binary runs `public-relay` on `127.0.0.1:18981`. It holds an in-memory directory and forwards encrypted traffic. This listener has no tunnel or preset lifetime. |

Both units run as separate dynamic users. They start at boot and restart after crashes. The gateway keeps its certificate state under `/var/lib/weightlink-edge`. There is no public control API or inference server. The pair has no shared database. Providers must register with **both** origins. Clients need **both** origins for fresh-request failover.

The pilot directory accepts unverified listings including simulations. The client must pin trusted keys or a verifier policy independently. A relay can see timing, usage, pricing and network metadata. Ordinary operators can see prompt text. Use synthetic traffic for acceptance. Do not advertise verified confidential service.

## 1 · Build and inspect locally

From the repository root on Apple silicon or Linux x86-64, run [the build script](../../scripts/build.sh) with Go 1.26.12 and `shasum` installed. This produces the Linux relay binary and `SHA256SUMS`. The checksums detect later changes to these files. They cannot authenticate the original source. The tests use Python 3.9+ and synthetic data.

```sh
./scripts/build.sh
shasum -a 256 -c SHA256SUMS
python3 -B operations/relay-pair/test_pair.py
python3 -B operations/relay-pair/test_check.py
```

Supply the original [Linux amd64 Caddy archive](https://github.com/caddyserver/caddy/releases/tag/v2.11.9) at the path specified by `CADDY`. The archive is a separate download. For offline packaging, use the commands below with a **new** output directory outside the repository. The example uses reserved domains. Substitute hostnames you control before preparing a real pair.

```sh
A=relay-a.example.org
B=relay-b.example.org
KIT=operations/relay-pair
CADDY="$HOME/Downloads/caddy_2.11.9_linux_amd64.tar.gz"
python3 -B "$KIT/pair.py" "$A" "$B" --caddy-archive "$CADDY" --output ../prepared
```

To let the script download Caddy directly from GitHub, replace `--caddy-archive "$CADDY"` with `--fetch-caddy`. Both options verify the release digest pinned in [pair.py](pair.py).

The two tar files include different site names, fixed IDs `relay-a` and `relay-b`, a common relay binary, gateway, services, installation script and file digests. Inspect the contents with `tar -tf ../prepared/relay-a.tar`. These files need no private keys. `--apply` regenerates the archives from the selected inputs. It never executes a tar file provided by another operator.

## 2 · Prerequisites for later deployment

- Pick two clean dedicated Linux x86-64 hosts running systemd, preferably in different regions or failure domains. The lab used 1 GiB RAM per VM. Size production memory and network capacity from sustained measurements.
- Point each DNS name directly at its assigned host. Check both A and AAAA records. Open inbound TCP 80 and 443 and allow outbound DNS and certificate issuance. Restrict SSH to administrators. Keep 18981 private. Configure a provider firewall and enforce a bandwidth budget. The kit leaves DNS, firewalls, billing and OS updates to the infrastructure owner.
- Configure two OpenSSH aliases, here `wl-a` and `wl-b`. Verify both SSH host keys independently. Use an authorized administrative account with noninteractive sudo or root. Keep SSH keys and secrets outside this repository. The installer needs Bash, Python 3, systemd, coreutils, iproute2 and tar. Run `--preflight` to check access, prerequisites and different OS machine identities. It does not establish physical independence or validate public DNS.
- Review [Caddy's certificate prerequisites](https://caddyserver.com/docs/automatic-https) and [WebSocket proxy settings](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy). Review the pinned release and Weightlink checksums before each new rollout.

## 3 · Authorized first installation only

Use the same shell variables as in step 1 and a local Caddy archive. The first command checks the hosts over SSH. **The second command installs services on both machines.** Run it only after checking the preflight results.

```sh
python3 -B "$KIT/pair.py" "$A" "$B" --ssh wl-a wl-b --preflight
```

```sh
python3 -B "$KIT/pair.py" "$A" "$B" --ssh wl-a wl-b --caddy-archive "$CADDY" --apply
```

The installer makes no cloud API calls and cannot provision a VPS. It requires verified SSH host keys, checks digests, refuses occupied ports and conflicting units, installs the files under `/opt/weightlink-relay/current` and enables the two services. A matching healthy installation is a no-op. Changes to an existing deployment are refused. Run a reviewed maintenance procedure for upgrades. The installer does not change the system Caddy configuration.

Installation is sequential. If B fails, A may already be running. Withhold both addresses until acceptance. Investigate failed installs before retrying. A local setup failure after staging attempts to remove the newly installed units, retains the failed files and preserves TLS state. Resolve stale files manually on the affected host. Never reset an existing certificate store just to retry a failed run.

## 4 · Acceptance before inviting any operator

Run from a client outside both hosts after DNS and TLS settle.

```sh
python3 -B "$KIT/check.py" "wss://$A" "wss://$B"
python3 -B "$KIT/check.py" "wss://$A" "wss://$B" --probe
```

The first check requires valid HTTPS, two distinct IDs, matching admission modes, and a successful WSS directory query for each origin. An empty directory is valid. The probe registers one temporary simulation, pins its key and requires a signed encrypted reply through **each** origin. It exits and disconnects the simulator. The probe refuses verifier-gated directories.

Before recruitment, confirm the hosts are independent, both survive a reboot, and fresh requests still succeed via the remaining relay during a controlled outage. Use an external monitor for HTTPS and WSS checks, certificate expiry, memory and egress. Observe a full day of availability before describing the pair as continuously available. This is a proposed release gate. No public uptime observation has been completed.

A disconnect interrupts existing streams. The [WebSocket adapter](../../public.go) closes each connection after at most 50 minutes, so test a long enough session to observe reconnects. Reconnection supports new work. Uncertain requests are never automatically replayed. Each relay accepts at most 128 WebSocket connections and [128 active jobs](../../transport/network.go). Shared provider capacity can reduce the usable total. Measure it before promising throughput.

## Operations and recovery

On each host, `systemctl status weightlink-edge weightlink-relay` shows process state. Use `journalctl -u weightlink-edge -u weightlink-relay --since "30 minutes ago"` to diagnose failures. Protect logs as metadata. `systemctl restart weightlink-relay` breaks active sessions on that host. Drain traffic first.

To withdraw one deployment, stop and disable `weightlink-edge.service` and `weightlink-relay.service` on that host with `sudo systemctl disable --now weightlink-edge.service weightlink-relay.service`. This leaves files and TLS state in place. For a planned pause, resume with `sudo systemctl enable --now weightlink-relay.service weightlink-edge.service` and repeat acceptance. Stopping software does not cancel a rented host or its charges.
