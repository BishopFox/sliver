# Transport Encryption

HTTP, DNS, and origin-to-server pivot sessions establish an application traffic key with a static hybrid ML-KEM-768/X25519 HPKE recipient on the server. Direct mTLS and WireGuard connections use their own transport handshakes and envelope signatures. The hybrid application exchange does not change those transport handshakes.

## Upgrading from an age-based server

**Existing implant builds are incompatible with the upgraded server.** HTTP, DNS, and pivot builds use a different key exchange. Direct mTLS and WireGuard builds also require a new envelope-signing seed. All transports require fresh builds after the upgrade. The `regenerate` command retrieves the archived binary, so a pre-upgrade build retrieved this way remains incompatible.

## Build Key Material

Each Go implant build has:

- The server's static hybrid HPKE public key. The server stores the corresponding private key.
- An implant-specific hybrid public/private key pair for pivot peer encryption. The server signs the public key with Minisign.
- An independent, random 32-byte `KeyExchangeAuthSecret` shared with the server for the application key exchange. It is not derived from an X25519 private key.
- An independent, random 32-byte `EnvelopeSigningSeed` for Ed25519 mTLS and WireGuard envelope signatures.
- The server's Minisign public key for verifying server signatures and signed pivot peer keys.

The build record stores the peer public-key digest, authentication secret, and other material needed by the server. These secrets are embedded in generated implants; anyone who extracts them from a build can impersonate that build.

## Implant-to-Server Session Initialization

1. The implant generates a fresh random 32-byte seed and seals it to the server's static hybrid public key with HPKE (ML-KEM-768/X25519, HKDF-SHA-256, and ChaCha20-Poly1305).
2. The initialization message contains `[SHA-256 of peer public key | version byte | HPKE ciphertext | HMAC-SHA-256 tag]`. Version 1 is the hybrid format; the tag authenticates the preceding fields under `KeyExchangeAuthSecret` with a protocol-specific label.
3. The server uses the digest to find the build, validates the message size and tag, decrypts the seed, and rejects a replay. It records replay state only after authentication.
4. Both sides derive the 32-byte session key with HKDF-SHA-256 from the seed and `KeyExchangeAuthSecret`, binding it to the hash of the complete initialization message.
5. The server encrypts the session identifier under that key and returns it to the implant. Successful decryption confirms that both sides derived the same key.
6. Subsequent application messages use ChaCha20-Poly1305 and per-session replay detection. Server-to-implant encrypted messages also carry a Minisign signature.

HTTP, DNS, and origin-to-server pivots use the same initialization format. The pivot's upstream implant relays the origin's message; it does not receive the origin-to-server session key.

## Implant-to-Implant Pivot Exchange

1. The initiating implant sends its hybrid pivot public key and its server-issued Minisign signature to the listening implant.
2. The listener verifies that signature, generates a random peer session key, and seals it to the initiator's hybrid public key with HPKE.
3. The listener returns the ciphertext, its own signed hybrid public key, and its peer identity. The initiator verifies the signed key and decrypts the peer session key.
4. Pivot peer traffic uses that key with ChaCha20-Poly1305. The initiator separately performs the implant-to-server initialization above for end-to-end traffic with the server.

## Security Boundaries

The hybrid KEM protects recorded initialization traffic against a future break of X25519 alone, assuming ML-KEM remains secure. This **static recipient does not provide forward secrecy** against later compromise of the server's long-term hybrid private key together with the build's authentication secret: recorded initializations can then reveal past session keys.

The peer-key and server-envelope Minisign signatures remain Ed25519, and direct WireGuard tunnel security remains separate. This exchange does not make every Sliver transport or signature post-quantum. The public-key digest can identify repeated callbacks from one build, and replay detection does not prevent valid encrypted messages from being reordered.
