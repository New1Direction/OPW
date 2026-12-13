# Collect a Weightlink guest report

Run this command **inside the measured Linux amd64 AMD SEV-SNP guest** with read and write access to the `/dev/sev-guest` character device. The collector checks a provider-signed session binding, requests a VMPL 0 report, saves it to a new private file, and prints the exact GPU challenge as 64 lowercase hexadecimal characters followed by a newline. It has no network client, credential input, report replay mode or software fallback. macOS and other unsupported systems return an error without a report or nonce.

## Build

From the separate `attest/snp` module, cache Go 1.26.12 dependencies before taking the build environment offline. Include the resulting executable in the independently reviewed guest image.

```sh
go mod download
GOPROXY=off go test -mod=readonly ./cmd/collect
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOPROXY=off go build -mod=readonly -o collect ./cmd/collect
```

## Run inside the guest

Obtain a fresh one-use challenge from the [independent verifier](../../JOINT.md). Keep the verifier's signing seed and nonce store outside the guest. Set `NONCE` to the verifier's original unpadded base64url challenge. Use a new private working directory per attempt and stop on any error.

```sh
set -eu
umask 077
work=$(mktemp -d)
./weightlink-v2 binding --policy policy.json --socket "$PRIVATE_DIR/wl.sock" \
  --challenge "$NONCE" > "$work/binding.json"
GPU_NONCE=$(./collect --binding "$work/binding.json" \
  --challenge "$NONCE" --report "$work/report.bin")
printf '%s\n' "$GPU_NONCE"
```

Use `GPU_NONCE` as the hex nonce for the [NVIDIA remote GPU attestation](https://docs.nvidia.com/attestation/quick-start-guide/latest/attestation-examples/hopper_single_gpu.html) of the enrolled devices. The value is the raw 32-byte binding commitment encoded in hex. The same bytes followed by 32 zero bytes occupy the CPU report's entire `REPORT_DATA` field. Do not hex-encode the base64url text or reuse a commitment from an earlier challenge.

Deliver the original binding, raw report and detached NVIDIA result to the independent verifier through the deployment's protected evidence channel. The verifier also needs the correct offline VCEK, ASK and ARK PEM bundle and current AMD revocation list. Keep reports private because they carry identifying platform information. Complete the workflow within the challenge's 120-second validity window.

## Boundary

The pinned Google client uses [Linux SNP_GET_REPORT](https://docs.kernel.org/virt/coco/sev-guest.html) with a fixed-size response. This profile deliberately uses the library's legacy raw ioctl interface to request the 1,184-byte report alone. It accepts no device path or VMPL override and does not fetch a certificate chain. The collector checks the binding's provider signature, commitment, supplied challenge, report shape, VMPL, VCEK signer, debugging restrictions and all 64 report-data bytes. It creates the output with mode 0600 and refuses to overwrite an existing file.

The collector cannot establish challenge freshness, launch identity, GPU attachment, protected key custody or inference. Only the independent verifier authenticates the SNP signature and checks enrolled policy pins, TCB, revocation and accelerator evidence. The offline tests use synthetic keys and a public fixture for structural checks. No live hardware is used.
