use std::time::Duration;

use futures::future::poll_fn;
use purecrypto::rng::{OsRng, RngCore};
use purecrypto::tls::tokio::TlsStream;
use purecrypto::tls::Connection as TlsConnection;
use tokio::net::TcpStream;
use tokio::sync::{mpsc, oneshot};
use tokio::time::{timeout, Instant};
use tokio_util::compat::TokioAsyncReadCompatExt;
use yamux::{Config as YamuxConfig, Connection, Mode};

use crate::wire::{self, Envelope, Message};
use crate::{
    endpoint_host, handle_request, read_signed_envelope, registration, signed_frame, tls_config,
    write_stream, Config, Result, SigningIdentity, VerifyingIdentity, MAX_ENVELOPE_BYTES,
};

const MSG_BEACON_REGISTER: u64 = 93;
const MSG_BEACON_TASKS: u64 = 94;

/// Register once, then make one short-lived mTLS connection per check-in.
/// Pending results remain queued if a connection or send fails.
pub async fn run(config: &Config, peer: &SigningIdentity, server: VerifyingIdentity) -> Result<()> {
    let id = instance_id();
    let mut registered = false;
    let mut pending_results: Vec<Envelope> = Vec::new();
    let mut next_checkin_at = Instant::now();

    loop {
        if !registered {
            let delay = next_delay_seconds(config);
            let register = registration(config)?;
            let frame = Envelope {
                id: 0,
                kind: MSG_BEACON_REGISTER,
                data: encode_registration(config, &id, &register, delay),
                unknown_message_type: false,
            };
            match exchange(config, peer, server, frame, false).await {
                Ok(_) => {
                    registered = true;
                    next_checkin_at = checkin_deadline(Instant::now(), delay);
                }
                Err(error) => {
                    eprintln!("zerg beacon registration failed: {error}");
                    tokio::time::sleep(Duration::from_secs(config.reconnect_seconds)).await;
                    continue;
                }
            }
        }

        // The prior check-in set this deadline. Its exchange and task handling
        // consume part of the advertised interval instead of adding to it.
        tokio::time::sleep(remaining_until(next_checkin_at, Instant::now())).await;
        let checkin_started = Instant::now();
        let next_checkin = next_delay_seconds(config);
        next_checkin_at = checkin_deadline(checkin_started, next_checkin);
        let sending_results = !pending_results.is_empty();
        let (data, count) = encode_checkin(&id, next_checkin, &pending_results)?;
        let frame = Envelope {
            id: 0,
            kind: MSG_BEACON_TASKS,
            data,
            unknown_message_type: false,
        };
        match exchange(config, peer, server, frame, !sending_results).await {
            Ok(Some(response)) if !sending_results => {
                if response.kind != MSG_BEACON_TASKS {
                    eprintln!(
                        "zerg beacon received an unexpected message type: {}",
                        response.kind
                    );
                    continue;
                }
                let tasks = match parse_tasks(&response.data) {
                    Ok(tasks) => tasks,
                    Err(error) => {
                        eprintln!("zerg beacon received an invalid task batch: {error}");
                        registered = false;
                        continue;
                    }
                };
                for request in tasks {
                    if request.id == 0 {
                        continue;
                    }
                    let id = request.id;
                    let kind = request.kind;
                    let response = handle_request(request).unwrap_or_else(|error| {
                        let mut inner = Vec::new();
                        wire::put_string(&mut inner, 1, &error.to_string());
                        let mut data = Vec::new();
                        wire::put_bytes(
                            &mut data,
                            if kind == wire::MSG_PING { 8 } else { 9 },
                            &inner,
                        );
                        Envelope {
                            id,
                            kind: 0,
                            data,
                            unknown_message_type: false,
                        }
                    });
                    pending_results.push(response);
                }
            }
            Ok(None) if sending_results => {
                pending_results.drain(..count);
            }
            Ok(_) => {}
            Err(error) => {
                eprintln!("zerg beacon check-in failed: {error}");
                registered = false;
                tokio::time::sleep(Duration::from_secs(config.reconnect_seconds)).await;
            }
        }
    }
}

fn checkin_deadline(start: Instant, interval_seconds: u64) -> Instant {
    start + Duration::from_secs(interval_seconds)
}

fn remaining_until(deadline: Instant, now: Instant) -> Duration {
    deadline.saturating_duration_since(now)
}

fn instance_id() -> String {
    let mut bytes = [0_u8; 16];
    OsRng.fill_bytes(&mut bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    let hex = wire::encode_hex(&bytes);
    format!(
        "{}-{}-{}-{}-{}",
        &hex[..8],
        &hex[8..12],
        &hex[12..16],
        &hex[16..20],
        &hex[20..]
    )
}

fn next_delay_seconds(config: &Config) -> u64 {
    if config.beacon_jitter_seconds == 0 {
        return config.beacon_interval_seconds;
    }
    config.beacon_interval_seconds + OsRng.next_u64() % config.beacon_jitter_seconds
}

fn encode_registration(config: &Config, id: &str, register: &[u8], next_checkin: u64) -> Vec<u8> {
    let mut message = Vec::new();
    wire::put_string(&mut message, 1, id);
    wire::put_number(
        &mut message,
        2,
        config.beacon_interval_seconds * 1_000_000_000,
    );
    wire::put_number(
        &mut message,
        3,
        config.beacon_jitter_seconds * 1_000_000_000,
    );
    wire::put_bytes(&mut message, 4, register);
    wire::put_number(&mut message, 5, next_checkin);
    message
}

fn encode_checkin(id: &str, next_checkin: u64, results: &[Envelope]) -> Result<(Vec<u8>, usize)> {
    let mut message = Vec::new();
    wire::put_string(&mut message, 1, id);
    let mut count = 0;
    for result in results {
        let encoded = wire::encode_envelope(result);
        if message.len() + encoded.len() + 32 > MAX_ENVELOPE_BYTES - 128 {
            break;
        }
        wire::put_bytes(&mut message, 2, &encoded);
        count += 1;
    }
    if !results.is_empty() && count == 0 {
        return Err("beacon task result exceeds envelope limit".into());
    }
    wire::put_number(&mut message, 3, next_checkin);
    Ok((message, count))
}

fn parse_tasks(data: &[u8]) -> Result<Vec<Envelope>> {
    let message = Message::parse(data)?;
    message
        .bytes_all(2)
        .into_iter()
        .map(wire::parse_envelope)
        .collect()
}

async fn exchange(
    config: &Config,
    peer: &SigningIdentity,
    server: VerifyingIdentity,
    request: Envelope,
    wait_for_response: bool,
) -> Result<Option<Envelope>> {
    let (host, authority) = endpoint_host(&config.endpoint)?;
    let tls_config = tls_config(config, host)?;
    let tcp = timeout(Duration::from_secs(10), TcpStream::connect(authority)).await??;
    let mut tls = timeout(
        Duration::from_secs(10),
        TlsStream::handshake(TlsConnection::client(&tls_config)?, tcp),
    )
    .await??;
    tokio::io::AsyncWriteExt::write_all(&mut tls, b"MUX/1").await?;
    let mut mux = Connection::new(tls.compat(), YamuxConfig::default(), Mode::Client);

    let frame = signed_frame(peer, &request)?;
    let stream = poll_fn(|cx| mux.poll_new_outbound(cx)).await?;
    let (sent_tx, mut sent_rx) = oneshot::channel();
    tokio::spawn(async move {
        let _ = sent_tx.send(write_stream(stream, frame).await);
    });
    let (incoming_tx, mut incoming_rx) = mpsc::unbounded_channel::<Result<Envelope>>();
    let mut sent = false;
    let mut closed = false;
    let mut inbound_reads = 0_usize;
    let deadline = tokio::time::sleep(Duration::from_secs(if wait_for_response { 10 } else { 1 }));
    tokio::pin!(deadline);

    loop {
        tokio::select! {
            biased;
            result = &mut sent_rx, if !sent => {
                result??;
                sent = true;
            }
            Some(result) = incoming_rx.recv() => {
                inbound_reads = inbound_reads.saturating_sub(1);
                let response = result?;
                if wait_for_response && response.kind == MSG_BEACON_TASKS {
                    return Ok(Some(response));
                }
            }
            inbound = poll_fn(|cx| mux.poll_next_inbound(cx)), if !closed => {
                match inbound {
                    Some(Ok(stream)) => {
                        inbound_reads += 1;
                        let tx = incoming_tx.clone();
                        tokio::spawn(async move {
                            let result = read_signed_envelope(stream, server).await;
                            let _ = tx.send(result);
                        });
                    }
                    Some(Err(error)) => return Err(error.into()),
                    None if sent && !wait_for_response => return Ok(None),
                    None if inbound_reads > 0 => closed = true,
                    None => return Err("beacon mTLS multiplexer closed".into()),
                }
            }
            _ = &mut deadline => {
                if !sent {
                    return Err("beacon message send timed out".into());
                }
                return if wait_for_response {
                    Err("beacon task response timed out".into())
                } else {
                    Ok(None)
                };
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn checkin_round_trip() {
        let tasks = vec![Envelope {
            id: 42,
            kind: 3,
            data: vec![8, 7],
            unknown_message_type: false,
        }];
        let (data, count) = encode_checkin("test-id", 10, &tasks).unwrap();
        assert_eq!(count, 1);
        let message = Message::parse(&data).unwrap();
        assert_eq!(message.string(1).unwrap(), "test-id");
        assert_eq!(message.number(3), 10);
        let decoded = parse_tasks(&data).unwrap();
        assert_eq!(decoded.len(), 1);
        assert_eq!(decoded[0].id, 42);
        assert_eq!(decoded[0].data, vec![8, 7]);
    }

    #[test]
    fn checkin_cadence_accounts_for_exchange_and_task_time() {
        let start = Instant::now();
        let deadline = checkin_deadline(start, 10);
        assert_eq!(
            remaining_until(deadline, start + Duration::from_secs(7)),
            Duration::from_secs(3)
        );
        assert_eq!(
            remaining_until(deadline, start + Duration::from_secs(12)),
            Duration::ZERO
        );
    }
}
