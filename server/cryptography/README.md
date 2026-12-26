# server/cryptography

This package manages the server's encryption keys and envelope signing identity.
The shared wire implementation is
`implant/sliver/source/cryptography/signatures`; Go uses `crypto/ed25519` and
`crypto/mldsa`. The Rust core implements the same format with `purecrypto`.

## Signature frame v2

Suite `1` requires **both Ed25519 and ML-DSA-65 signatures**. This is Sliver's
application framing format. It does not use a Minisign or X.509 composite
signature encoding.

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 4 | ASCII `SLV2` |
| 4 | 1 | Version: `2` |
| 5 | 1 | Suite: `1` (Ed25519 + ML-DSA-65) |
| 6 | 1 | Sender role: `1` server, `2` implant |
| 7 | 1 | Purpose, listed below |
| 8 | 32 | Signing key ID |
| 40 | 4 | Payload length, unsigned little-endian |
| 44 | 64 | Ed25519 signature |
| 108 | 3309 | ML-DSA-65 signature |
| 3417 | payload length | Exact payload bytes |

Both signatures cover the exact byte string:

```text
"sliver-signature-v2\x00" || header[0:44] || payload
```

Here `\x00` is one zero byte. ML-DSA additionally uses the FIPS 204 context
`sliver-signature-v2`. The payload is signed directly, without an application
prehash or protobuf reserialization. An envelope is serialized once, verified
as received, and only then unmarshaled.

| Purpose | Value | Payload and use |
| --- | --- | --- |
| Envelope | 1 | Serialized protobuf envelope on mTLS and WireGuard, both directions |
| Ciphertext | 2 | Server-to-implant ciphertext for HTTP, DNS, and server pivot traffic |
| Bootstrap | 3 | Server-to-implant encrypted session initialization response for HTTP, DNS, and pivots |
| Peer key | 4 | Exact serialized hybrid KEM public-key string, authenticated by the server |

Receivers supply the expected role and purpose; they do not accept these values
as choices made by the frame. They enforce fixed signature sizes, the configured
payload limit, exact payload length, key identity, and both signatures. Invalid
or unsupported formats fail closed. There is no version negotiation,
classical-only verification mode, or fallback to Minisign. Legacy builds must
be replaced with builds provisioned with the v2 signing material.

## Key encoding and lifecycle

The public-key bundle is 1984 bytes: the 32-byte Ed25519 public key followed by
the 1952-byte ML-DSA-65 public key. The key ID is:

```text
SHA-256("sliver-signature-key-v2\x00" || byte(1) || public_key_bundle)
```

Build material stores public-key bundles and each 32-byte seed as unpadded
standard base64, the key ID as lowercase hex, and the suite as a separate field.
The Ed25519 and ML-DSA seeds are generated independently; neither is derived from
the KEM identity or the key-exchange authentication secret.

The server has one persistent envelope signing identity in the database key
`server.envelope-signing-v2`. First initialization atomically stores a candidate
only if the key is absent, then loads the persisted winner. Successful loading
is cached in the process. Storage or decoding failures are returned to callers;
they do not generate a replacement identity. The database record is JSON with
version, suite, and both private seeds. Backups must preserve this record.

New build provisioning creates the implant's two independent signing seeds and
stores the corresponding public bundle, suite, and key ID. Each generated
implant pins the server's public bundle. Server envelope verification looks up
the build's public verification material; it does not derive a key from a
private seed while processing a frame. There is no runtime server key-rotation
or certificate-chain mechanism in this version. Changing the server identity
requires explicitly provisioning replacement builds with the new pin.

Peer key certificates are unpadded base64 encodings of a server-signed v2 frame
with purpose `4`. Verification also compares the authenticated payload with the
exact peer key supplied by the caller.

## Encryption and replay behavior

This signature format authenticates messages; it does not change the transport
TLS/WireGuard handshakes or the existing hybrid KEM exchange. HTTP, DNS, and
pivot implant-to-server messages retain their existing AEAD authentication.
Server-to-implant ciphertext is verified before AEAD decryption. The bootstrap
and traffic purposes cannot substitute for each other.

Signatures do not themselves provide freshness. Existing cipher contexts retain
their per-context ciphertext replay checks, and a failed signature is rejected
before decryption or replay-state updates. Envelope transport behavior and
ordering remain the responsibility of the existing transport implementations.

Run unit and interoperability checks through `./go-tests.sh`, as required by
the repository guidelines.
