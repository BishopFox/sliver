use super::{Result, MAX_ENVELOPE_BYTES};
use purecrypto::ec::{Ed25519PrivateKey, Ed25519PublicKey, Ed25519Signature};
use purecrypto::hash::sha256;
use purecrypto::mldsa::{MlDsa65PrivateKey, MlDsa65PublicKey};
use purecrypto::rng::OsRng;

pub const HEADER_SIZE: usize = 44;
pub const PREFIX_SIZE: usize = HEADER_SIZE + 64 + 3309;
pub const PUBLIC_KEY_SIZE: usize = 32 + 1952;
pub const SUITE: u32 = 1;
pub const ROLE_SERVER: u8 = 1;
pub const ROLE_IMPLANT: u8 = 2;
const PURPOSE_ENVELOPE: u8 = 1;
const DOMAIN: &[u8] = b"sliver-signature-v2\0";
const CONTEXT: &[u8] = b"sliver-signature-v2";

pub struct SigningIdentity {
    classical: Ed25519PrivateKey,
    quantum: MlDsa65PrivateKey,
    pub public: VerifyingIdentity,
}

#[derive(Clone, Copy)]
pub struct VerifyingIdentity {
    pub bytes: [u8; PUBLIC_KEY_SIZE],
    pub id: [u8; 32],
}

impl VerifyingIdentity {
    pub fn from_bytes(bytes: &[u8]) -> Result<Self> {
        let bytes: [u8; PUBLIC_KEY_SIZE] = bytes
            .try_into()
            .map_err(|_| "invalid envelope public key length")?;
        MlDsa65PublicKey::from_bytes(&bytes[32..]).map_err(|_| "invalid ML-DSA public key")?;
        let mut input = b"sliver-signature-key-v2\0".to_vec();
        input.push(SUITE as u8);
        input.extend_from_slice(&bytes);
        Ok(Self {
            bytes,
            id: sha256(&input),
        })
    }

    pub fn payload_size(&self, prefix: &[u8], role: u8) -> Result<usize> {
        if prefix.len() != PREFIX_SIZE
            || &prefix[..4] != b"SLV2"
            || prefix[4] != 2
            || prefix[5] != SUITE as u8
            || prefix[6] != role
            || prefix[7] != PURPOSE_ENVELOPE
            || prefix[8..40] != self.id
        {
            return Err("unexpected envelope signing header".into());
        }
        let length = u32::from_le_bytes(prefix[40..44].try_into()?) as usize;
        if length == 0 || length > MAX_ENVELOPE_BYTES {
            return Err("invalid envelope size".into());
        }
        Ok(length)
    }

    pub fn verify(&self, prefix: &[u8], payload: &[u8], role: u8) -> Result<()> {
        if self.payload_size(prefix, role)? != payload.len() {
            return Err("envelope payload length mismatch".into());
        }
        let message = signed_message(&prefix[..HEADER_SIZE], payload);
        let classical =
            Ed25519Signature::from_bytes(prefix[HEADER_SIZE..HEADER_SIZE + 64].try_into()?);
        Ed25519PublicKey::from_bytes(self.bytes[..32].try_into()?)
            .verify(&message, &classical)
            .map_err(|_| "invalid Ed25519 envelope signature")?;
        let quantum = MlDsa65PublicKey::from_bytes(&self.bytes[32..])
            .map_err(|_| "invalid ML-DSA public key")?;
        if !quantum.verify(&prefix[HEADER_SIZE + 64..], &message, CONTEXT) {
            return Err("invalid ML-DSA envelope signature".into());
        }
        Ok(())
    }
}

impl SigningIdentity {
    pub fn from_seeds(ed_seed: [u8; 32], pq_seed: [u8; 32]) -> Result<Self> {
        let classical = Ed25519PrivateKey::from_bytes(ed_seed);
        let (quantum, quantum_public) = MlDsa65PrivateKey::from_seed(&pq_seed);
        let mut public = Vec::with_capacity(PUBLIC_KEY_SIZE);
        public.extend_from_slice(&classical.public_key().to_bytes());
        public.extend_from_slice(quantum_public.to_bytes());
        Ok(Self {
            classical,
            quantum,
            public: VerifyingIdentity::from_bytes(&public)?,
        })
    }

    pub fn sign(&self, payload: &[u8], role: u8) -> Result<Vec<u8>> {
        if payload.is_empty() || payload.len() > MAX_ENVELOPE_BYTES {
            return Err("invalid outgoing envelope size".into());
        }
        let mut header = [0u8; HEADER_SIZE];
        header[..4].copy_from_slice(b"SLV2");
        header[4..8].copy_from_slice(&[2, SUITE as u8, role, PURPOSE_ENVELOPE]);
        header[8..40].copy_from_slice(&self.public.id);
        header[40..44].copy_from_slice(&(payload.len() as u32).to_le_bytes());
        let message = signed_message(&header, payload);
        let classical = self.classical.sign(&message);
        let quantum = self
            .quantum
            .sign(&mut OsRng, &message, CONTEXT)
            .map_err(|_| "ML-DSA envelope signing failed")?;
        let mut frame = Vec::with_capacity(PREFIX_SIZE + payload.len());
        frame.extend_from_slice(&header);
        frame.extend_from_slice(&classical.to_bytes());
        frame.extend_from_slice(&quantum);
        frame.extend_from_slice(payload);
        Ok(frame)
    }
}

fn signed_message(header: &[u8], payload: &[u8]) -> Vec<u8> {
    let mut message = Vec::with_capacity(DOMAIN.len() + header.len() + payload.len());
    message.extend_from_slice(DOMAIN);
    message.extend_from_slice(header);
    message.extend_from_slice(payload);
    message
}

#[cfg(test)]
mod tests {
    use super::*;
    use base64::Engine;

    #[test]
    fn both_signatures_and_header_are_required() {
        let signer = SigningIdentity::from_seeds([0x21; 32], [0x45; 32]).unwrap();
        let frame = signer.sign(b"envelope payload", ROLE_SERVER).unwrap();
        let public = signer.public;
        public
            .verify(&frame[..PREFIX_SIZE], &frame[PREFIX_SIZE..], ROLE_SERVER)
            .unwrap();
        for position in [
            0,
            4,
            5,
            6,
            7,
            8,
            40,
            HEADER_SIZE,
            HEADER_SIZE + 64,
            PREFIX_SIZE,
        ] {
            let mut changed = frame.clone();
            changed[position] ^= 1;
            assert!(public
                .verify(
                    &changed[..PREFIX_SIZE],
                    &changed[PREFIX_SIZE..],
                    ROLE_SERVER
                )
                .is_err());
        }
        assert!(public
            .verify(&frame[..PREFIX_SIZE], &frame[PREFIX_SIZE..], ROLE_IMPLANT)
            .is_err());
        assert!(public
            .verify(
                &frame[..PREFIX_SIZE - 1],
                &frame[PREFIX_SIZE..],
                ROLE_SERVER
            )
            .is_err());
        assert!(public.verify(&[0u8; 74], b"legacy", ROLE_SERVER).is_err());
    }

    #[derive(serde::Deserialize)]
    struct InteropFixture {
        ed_seed: String,
        pq_seed: String,
        public_key: String,
        server_frame: String,
        output_path: String,
    }

    #[test]
    fn go_rust_signature_interoperability() {
        let fixture_path = std::env::var("SLIVER_SIGNATURE_FIXTURE")
            .expect("Go test runner must provide interoperability fixture");
        let fixture: InteropFixture =
            serde_json::from_slice(&std::fs::read(fixture_path).unwrap()).unwrap();
        let decode = |value: &str| {
            base64::engine::general_purpose::STANDARD_NO_PAD
                .decode(value)
                .unwrap()
        };
        let signer = SigningIdentity::from_seeds(
            decode(&fixture.ed_seed).try_into().unwrap(),
            decode(&fixture.pq_seed).try_into().unwrap(),
        )
        .unwrap();
        assert_eq!(signer.public.bytes.as_slice(), decode(&fixture.public_key));
        let frame = decode(&fixture.server_frame);
        signer
            .public
            .verify(&frame[..PREFIX_SIZE], &frame[PREFIX_SIZE..], ROLE_SERVER)
            .unwrap();
        let response = signer.sign(&frame[PREFIX_SIZE..], ROLE_IMPLANT).unwrap();
        std::fs::write(fixture.output_path, response).unwrap();
    }
}
