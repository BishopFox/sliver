use super::Result;

pub const MSG_REGISTER: u64 = 1;
pub const MSG_PING: u64 = 3;

// These values are the append-only message IDs in protobuf/sliverpb/constants.go.
pub const MSG_LS_REQ: u64 = 5;
pub const MSG_LS: u64 = 6;
pub const MSG_DOWNLOAD_REQ: u64 = 7;
pub const MSG_DOWNLOAD: u64 = 8;
pub const MSG_UPLOAD_REQ: u64 = 9;
pub const MSG_UPLOAD: u64 = 10;
pub const MSG_CD_REQ: u64 = 11;
pub const MSG_PWD_REQ: u64 = 12;
pub const MSG_PWD: u64 = 13;
pub const MSG_RM_REQ: u64 = 14;
pub const MSG_RM: u64 = 15;
pub const MSG_MKDIR_REQ: u64 = 16;
pub const MSG_MKDIR: u64 = 17;
pub const MSG_MV_REQ: u64 = 98;
pub const MSG_MV: u64 = 99;
pub const MSG_CP_REQ: u64 = 127;
pub const MSG_CP: u64 = 128;

enum FieldValue<'a> {
    Number(u64),
    Bytes(&'a [u8]),
}

/// A small protobuf reader for the request and response messages used by Zerg.
/// Unknown fields are skipped so newer Sliver messages remain compatible.
pub struct Message<'a> {
    fields: Vec<(u64, FieldValue<'a>)>,
}

impl<'a> Message<'a> {
    pub fn parse(data: &'a [u8]) -> Result<Self> {
        let mut fields = Vec::new();
        let mut cursor = 0;
        while cursor < data.len() {
            if fields.len() >= 10_000 {
                return Err("too many protobuf fields".into());
            }
            let tag = read_varint(data, &mut cursor)?;
            let field = tag >> 3;
            if field == 0 {
                return Err("invalid protobuf field number".into());
            }
            match tag & 7 {
                0 => fields.push((field, FieldValue::Number(read_varint(data, &mut cursor)?))),
                2 => fields.push((field, FieldValue::Bytes(read_bytes(data, &mut cursor)?))),
                wire => skip_field(data, &mut cursor, wire)?,
            }
        }
        Ok(Self { fields })
    }

    pub fn number(&self, field: u64) -> u64 {
        self.fields
            .iter()
            .rev()
            .find_map(|(number, value)| match (number, value) {
                (&number, FieldValue::Number(value)) if number == field => Some(*value),
                _ => None,
            })
            .unwrap_or_default()
    }

    pub fn bool(&self, field: u64) -> bool {
        self.number(field) != 0
    }

    pub fn bytes(&self, field: u64) -> Option<&'a [u8]> {
        self.fields
            .iter()
            .rev()
            .find_map(|(number, value)| match (number, value) {
                (&number, FieldValue::Bytes(value)) if number == field => Some(*value),
                _ => None,
            })
    }

    pub fn bytes_all(&self, field: u64) -> Vec<&'a [u8]> {
        self.fields
            .iter()
            .filter_map(|(number, value)| match (number, value) {
                (&number, FieldValue::Bytes(value)) if number == field => Some(*value),
                _ => None,
            })
            .collect()
    }

    pub fn string(&self, field: u64) -> Result<&'a str> {
        Ok(std::str::from_utf8(self.bytes(field).unwrap_or_default())?)
    }
}

pub struct Envelope {
    pub id: u64,
    pub kind: u64,
    pub data: Vec<u8>,
    pub unknown_message_type: bool,
}

pub fn encode_envelope(envelope: &Envelope) -> Vec<u8> {
    let mut encoded = Vec::new();
    put_number(&mut encoded, 1, envelope.id);
    put_number(&mut encoded, 2, envelope.kind);
    if !envelope.data.is_empty() {
        put_bytes(&mut encoded, 3, &envelope.data);
    }
    if envelope.unknown_message_type {
        put_number(&mut encoded, 4, 1);
    }
    encoded
}

pub fn parse_envelope(data: &[u8]) -> Result<Envelope> {
    let mut envelope = Envelope {
        id: 0,
        kind: 0,
        data: Vec::new(),
        unknown_message_type: false,
    };
    let mut cursor = 0;
    while cursor < data.len() {
        let tag = read_varint(data, &mut cursor)?;
        match (tag >> 3, tag & 7) {
            (1, 0) => envelope.id = read_varint(data, &mut cursor)?,
            (2, 0) => envelope.kind = read_varint(data, &mut cursor)?,
            (3, 2) => envelope.data = read_bytes(data, &mut cursor)?.to_vec(),
            (4, 0) => envelope.unknown_message_type = read_varint(data, &mut cursor)? != 0,
            (_, wire) => skip_field(data, &mut cursor, wire)?,
        }
    }
    Ok(envelope)
}

pub fn parse_ping_nonce(data: &[u8]) -> Result<u64> {
    let mut nonce = 0;
    let mut cursor = 0;
    while cursor < data.len() {
        let tag = read_varint(data, &mut cursor)?;
        match (tag >> 3, tag & 7) {
            (1, 0) => nonce = read_varint(data, &mut cursor)?,
            (_, wire) => skip_field(data, &mut cursor, wire)?,
        }
    }
    Ok(nonce)
}

pub fn put_number(out: &mut Vec<u8>, field: u64, value: u64) {
    if value != 0 {
        put_varint(out, field << 3);
        put_varint(out, value);
    }
}

pub fn put_string(out: &mut Vec<u8>, field: u64, value: &str) {
    if !value.is_empty() {
        put_bytes(out, field, value.as_bytes());
    }
}

pub fn put_bytes(out: &mut Vec<u8>, field: u64, value: &[u8]) {
    put_varint(out, (field << 3) | 2);
    put_varint(out, value.len() as u64);
    out.extend_from_slice(value);
}

fn put_varint(out: &mut Vec<u8>, mut value: u64) {
    while value >= 0x80 {
        out.push((value as u8) | 0x80);
        value >>= 7;
    }
    out.push(value as u8);
}

fn read_varint(data: &[u8], cursor: &mut usize) -> Result<u64> {
    let mut value = 0_u64;
    for index in 0..10 {
        let byte = *data.get(*cursor).ok_or("truncated protobuf varint")?;
        *cursor += 1;
        if index == 9 && byte > 1 {
            return Err("protobuf varint overflow".into());
        }
        value |= ((byte & 0x7f) as u64) << (index * 7);
        if byte & 0x80 == 0 {
            return Ok(value);
        }
    }
    Err("protobuf varint overflow".into())
}

fn read_bytes<'a>(data: &'a [u8], cursor: &mut usize) -> Result<&'a [u8]> {
    let length = read_varint(data, cursor)?;
    let end = cursor
        .checked_add(length.try_into()?)
        .ok_or("protobuf length overflow")?;
    let bytes = data.get(*cursor..end).ok_or("truncated protobuf field")?;
    *cursor = end;
    Ok(bytes)
}

fn skip_field(data: &[u8], cursor: &mut usize, wire: u64) -> Result<()> {
    match wire {
        0 => {
            read_varint(data, cursor)?;
        }
        1 => {
            *cursor = cursor.checked_add(8).ok_or("protobuf length overflow")?;
        }
        2 => {
            read_bytes(data, cursor)?;
        }
        5 => {
            *cursor = cursor.checked_add(4).ok_or("protobuf length overflow")?;
        }
        _ => return Err("unsupported protobuf wire type".into()),
    }
    if *cursor > data.len() {
        return Err("truncated protobuf field".into());
    }
    Ok(())
}

pub fn decode_hex(value: &str) -> Result<Vec<u8>> {
    if value.len() % 2 != 0 {
        return Err("invalid hexadecimal key ID".into());
    }
    value
        .as_bytes()
        .chunks_exact(2)
        .map(|pair| {
            let digits = std::str::from_utf8(pair)?;
            Ok(u8::from_str_radix(digits, 16)?)
        })
        .collect()
}

pub fn encode_hex(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut text = String::with_capacity(bytes.len() * 2);
    for byte in bytes {
        text.push(HEX[(byte >> 4) as usize] as char);
        text.push(HEX[(byte & 15) as usize] as char);
    }
    text
}
