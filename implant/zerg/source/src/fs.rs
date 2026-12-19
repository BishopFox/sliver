use std::fs::{self, File, OpenOptions};
use std::io::{self, Read, Seek, SeekFrom, Write};
use std::path::{Component, Path, PathBuf};
use std::sync::Mutex;
use std::time::UNIX_EPOCH;

use flate2::read::GzDecoder;
use flate2::write::GzEncoder;
use flate2::Compression;
use glob::Pattern;
use tar::{Archive, Builder};

use crate::wire::{self, Message};
use crate::Result;

const MAX_FILE_BYTES: u64 = 64 << 20;
// Leave room for the surrounding Envelope and beacon task batch fields.
const MAX_RESPONSE_BYTES: usize = 3 << 20;

// The process working directory is shared by all requests. Serialize these
// operations so a relative path cannot observe a concurrent cd halfway through.
static FILESYSTEM: Mutex<()> = Mutex::new(());

pub fn handle(kind: u64, data: &[u8]) -> Result<Option<(u64, Vec<u8>)>> {
    let response_kind = match kind {
        wire::MSG_LS_REQ => wire::MSG_LS,
        wire::MSG_CD_REQ | wire::MSG_PWD_REQ => wire::MSG_PWD,
        wire::MSG_RM_REQ => wire::MSG_RM,
        wire::MSG_MKDIR_REQ => wire::MSG_MKDIR,
        wire::MSG_MV_REQ => wire::MSG_MV,
        wire::MSG_CP_REQ => wire::MSG_CP,
        wire::MSG_DOWNLOAD_REQ => wire::MSG_DOWNLOAD,
        wire::MSG_UPLOAD_REQ => wire::MSG_UPLOAD,
        _ => return Ok(None),
    };
    let request = Message::parse(data)?;
    let _guard = FILESYSTEM.lock().map_err(|_| "filesystem lock poisoned")?;
    let response = match kind {
        wire::MSG_LS_REQ => ls(&request),
        wire::MSG_CD_REQ => cd(&request),
        wire::MSG_PWD_REQ => pwd(),
        wire::MSG_RM_REQ => rm(&request),
        wire::MSG_MKDIR_REQ => mkdir(&request),
        wire::MSG_MV_REQ => mv(&request),
        wire::MSG_CP_REQ => cp(&request),
        wire::MSG_DOWNLOAD_REQ => download(&request),
        wire::MSG_UPLOAD_REQ => upload(&request),
        _ => unreachable!(),
    };
    Ok(Some((response_kind, response)))
}

fn path_argument(request: &Message<'_>, field: u64) -> Result<PathBuf> {
    let value = request.string(field)?;
    if value.is_empty() {
        return Err("path is empty".into());
    }
    Ok(PathBuf::from(value))
}

fn absolute(path: &Path) -> Result<PathBuf> {
    Ok(std::path::absolute(path)?)
}

fn path_text(path: &Path) -> String {
    path.to_string_lossy().into_owned()
}

fn error_response(out: &mut Vec<u8>, error: &dyn std::fmt::Display) {
    let mut response = Vec::new();
    wire::put_string(&mut response, 1, &error.to_string());
    wire::put_bytes(out, 9, &response);
}

fn pwd() -> Vec<u8> {
    let mut out = Vec::new();
    match std::env::current_dir() {
        Ok(path) => wire::put_string(&mut out, 1, &path_text(&path)),
        Err(error) => error_response(&mut out, &error),
    }
    out
}

fn cd(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let result = path_argument(request, 1).and_then(|path| {
        std::env::set_current_dir(path)?;
        Ok(())
    });
    match std::env::current_dir() {
        Ok(path) => wire::put_string(&mut out, 1, &path_text(&path)),
        Err(error) if result.is_ok() => error_response(&mut out, &error),
        Err(_) => {}
    }
    if let Err(error) = result {
        error_response(&mut out, error.as_ref());
    }
    out
}

fn ls(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let raw = match request.string(1) {
        Ok("") => ".",
        Ok(path) => path,
        Err(error) => {
            error_response(&mut out, error.as_ref());
            return out;
        }
    };
    let requested = Path::new(raw);
    let (directory, filter, include_root) = match fs::metadata(requested) {
        Ok(metadata) if metadata.is_dir() => (requested.to_path_buf(), None, true),
        _ => {
            let parent = requested
                .parent()
                .filter(|path| !path.as_os_str().is_empty());
            let name = requested
                .file_name()
                .and_then(|name| name.to_str())
                .unwrap_or(raw);
            (
                parent.unwrap_or(Path::new(".")).to_path_buf(),
                Some(name),
                false,
            )
        }
    };
    let directory = match absolute(&directory) {
        Ok(path) => path,
        Err(error) => {
            error_response(&mut out, error.as_ref());
            return out;
        }
    };
    wire::put_string(&mut out, 1, &path_text(&directory));
    wire::put_string(&mut out, 4, "UTC");

    let pattern = match filter.map(Pattern::new).transpose() {
        Ok(pattern) => pattern,
        Err(error) => {
            error_response(&mut out, &error);
            return out;
        }
    };
    let entries = match fs::read_dir(&directory) {
        Ok(entries) => entries,
        Err(error) => {
            error_response(&mut out, &error);
            return out;
        }
    };
    wire::put_number(&mut out, 2, 1);
    if include_root {
        if let Ok(info) = file_info(&directory, ".") {
            wire::put_bytes(&mut out, 3, &info);
        }
    }
    let mut files = Vec::new();
    let mut listing_bytes = out.len();
    for entry in entries {
        match entry {
            Ok(entry) => {
                if files.len() >= 10_000 {
                    error_response(&mut out, &"directory has too many entries");
                    return out;
                }
                let name = entry.file_name().to_string_lossy().into_owned();
                if pattern
                    .as_ref()
                    .is_some_and(|pattern| !pattern.matches(&name))
                {
                    continue;
                }
                match file_info(&entry.path(), &name) {
                    Ok(info) => {
                        listing_bytes += info.len() + 8;
                        if listing_bytes > MAX_RESPONSE_BYTES {
                            error_response(&mut out, &"directory listing exceeds response limit");
                            return out;
                        }
                        files.push(info);
                    }
                    Err(error) => {
                        error_response(&mut out, error.as_ref());
                        return out;
                    }
                }
            }
            Err(error) => {
                error_response(&mut out, &error);
                return out;
            }
        }
    }
    files.sort_by(|left, right| left.cmp(right));
    for info in files {
        if out.len() + info.len() + 8 > MAX_RESPONSE_BYTES {
            error_response(&mut out, &"directory listing exceeds response limit");
            return out;
        }
        wire::put_bytes(&mut out, 3, &info);
    }
    out
}

fn file_info(path: &Path, name: &str) -> Result<Vec<u8>> {
    let metadata = fs::symlink_metadata(path)?;
    let mut out = Vec::new();
    wire::put_string(&mut out, 1, name);
    wire::put_number(&mut out, 2, u64::from(metadata.is_dir()));
    wire::put_number(&mut out, 3, metadata.len());
    if let Ok(time) = metadata.modified() {
        if let Ok(duration) = time.duration_since(UNIX_EPOCH) {
            wire::put_number(&mut out, 4, duration.as_secs());
        }
    }
    wire::put_string(&mut out, 5, &mode_text(&metadata));
    if metadata.file_type().is_symlink() {
        if let Ok(target) = fs::read_link(path) {
            wire::put_string(&mut out, 6, &path_text(&target));
        }
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::MetadataExt;
        wire::put_string(&mut out, 7, &metadata.uid().to_string());
        wire::put_string(&mut out, 8, &metadata.gid().to_string());
    }
    Ok(out)
}

#[cfg(unix)]
fn mode_text(metadata: &fs::Metadata) -> String {
    use std::os::unix::fs::PermissionsExt;
    let mode = metadata.permissions().mode();
    let kind = if metadata.is_dir() {
        'd'
    } else if metadata.file_type().is_symlink() {
        'L'
    } else {
        '-'
    };
    let mut text = String::with_capacity(10);
    text.push(kind);
    for mask in [
        0o400, 0o200, 0o100, 0o040, 0o020, 0o010, 0o004, 0o002, 0o001,
    ] {
        text.push(if mode & mask == 0 {
            '-'
        } else if mask & 0o444 != 0 {
            'r'
        } else if mask & 0o222 != 0 {
            'w'
        } else {
            'x'
        });
    }
    text
}

#[cfg(not(unix))]
fn mode_text(metadata: &fs::Metadata) -> String {
    let kind = if metadata.is_dir() { 'd' } else { '-' };
    let mut text = kind.to_string();
    text.push_str(if metadata.permissions().readonly() {
        "r--r--r--"
    } else {
        "rw-rw-rw-"
    });
    text
}

fn mkdir(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    match path_argument(request, 1).and_then(|path| absolute(&path)) {
        Ok(path) => {
            wire::put_string(&mut out, 1, &path_text(&path));
            if let Err(error) = fs::create_dir_all(&path) {
                error_response(&mut out, &error);
            }
        }
        Err(error) => error_response(&mut out, error.as_ref()),
    }
    out
}

fn rm(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    match path_argument(request, 1).and_then(|path| absolute(&path)) {
        Ok(path) => {
            wire::put_string(&mut out, 1, &path_text(&path));
            let result = if request.bool(3) {
                remove_target(&path, request.bool(2))
            } else {
                is_volume_root(&path).and_then(|root| {
                    if root {
                        Err(io::Error::other(
                            "refusing to remove volume root without force",
                        ))
                    } else {
                        remove_target(&path, request.bool(2))
                    }
                })
            };
            if let Err(error) = result {
                error_response(&mut out, &error);
            }
        }
        Err(error) => error_response(&mut out, error.as_ref()),
    }
    out
}

fn is_volume_root(path: &Path) -> io::Result<bool> {
    // Removing a symlink to a root removes only the link. For other paths,
    // resolve dot segments and symlinked parents before checking the root.
    if fs::symlink_metadata(path)?.file_type().is_symlink() {
        return Ok(false);
    }
    Ok(fs::canonicalize(path)?.parent().is_none())
}

fn remove_target(path: &Path, recursive: bool) -> io::Result<()> {
    let metadata = fs::symlink_metadata(path)?;
    if metadata.file_type().is_symlink() {
        return remove_symlink(path);
    }
    if metadata.is_dir() {
        if recursive {
            fs::remove_dir_all(path)
        } else {
            fs::remove_dir(path)
        }
    } else {
        fs::remove_file(path)
    }
}

#[cfg(unix)]
fn remove_symlink(path: &Path) -> io::Result<()> {
    fs::remove_file(path)
}

#[cfg(windows)]
fn remove_symlink(path: &Path) -> io::Result<()> {
    if path.is_dir() {
        fs::remove_dir(path)
    } else {
        fs::remove_file(path)
    }
}

fn mv(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let src = request.string(1);
    let dst = request.string(2);
    match (src, dst) {
        (Ok(src), Ok(dst)) if !src.is_empty() && !dst.is_empty() => {
            wire::put_string(&mut out, 1, src);
            wire::put_string(&mut out, 2, dst);
            if let Err(error) = fs::rename(src, dst) {
                error_response(&mut out, &error);
            }
        }
        _ => error_response(&mut out, &"source or destination path is empty or invalid"),
    }
    out
}

fn cp(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let src = request.string(1);
    let dst = request.string(2);
    match (src, dst) {
        (Ok(src), Ok(dst)) if !src.is_empty() && !dst.is_empty() => {
            wire::put_string(&mut out, 1, src);
            wire::put_string(&mut out, 2, dst);
            match fs::copy(src, dst) {
                Ok(bytes) => wire::put_number(&mut out, 3, bytes),
                Err(error) => error_response(&mut out, &error),
            }
        }
        _ => error_response(&mut out, &"source or destination path is empty or invalid"),
    }
    out
}

fn download(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let path = match path_argument(request, 1).and_then(|path| absolute(&path)) {
        Ok(path) => path,
        Err(error) => {
            error_response(&mut out, error.as_ref());
            return out;
        }
    };
    wire::put_string(&mut out, 1, &path_text(&path));
    if request.number(2) != 0 || request.number(3) != 0 {
        error_response(
            &mut out,
            &"download start and stop offsets are not supported",
        );
        return out;
    }
    if !path.exists() && path_text(&path).contains(['*', '?', '[']) {
        error_response(&mut out, &"glob downloads are not supported");
        return out;
    }
    let is_dir = path.is_dir();
    if is_dir && request.bool(7) {
        error_response(&mut out, &"download is restricted to a file");
        return out;
    }
    let max_bytes = request.number(5) as i64;
    let max_lines = request.number(6) as i64;
    if is_dir && (max_bytes != 0 || max_lines != 0) {
        error_response(&mut out, &"byte and line limits require a file download");
        return out;
    }
    let result = if is_dir {
        archive_directory(&path, request.bool(4)).and_then(|(archive, read_files, unreadable)| {
            Ok((gzip_bytes(&archive)?, read_files, unreadable))
        })
    } else {
        read_file(&path, max_bytes, max_lines).and_then(|bytes| Ok((gzip_bytes(&bytes)?, 1, 0)))
    };
    match result {
        Ok((bytes, read_files, unreadable))
            if bytes.len() + out.len() + 64 <= MAX_RESPONSE_BYTES =>
        {
            wire::put_string(&mut out, 2, "gzip");
            wire::put_number(&mut out, 3, 1);
            wire::put_bytes(&mut out, 6, &bytes);
            wire::put_number(&mut out, 7, u64::from(is_dir));
            wire::put_number(&mut out, 8, read_files);
            wire::put_number(&mut out, 10, unreadable);
        }
        Ok(_) => error_response(&mut out, &"download exceeds response limit"),
        Err(error) => error_response(&mut out, error.as_ref()),
    }
    out
}

fn gzip_bytes(data: &[u8]) -> Result<Vec<u8>> {
    let mut encoder = GzEncoder::new(Vec::new(), Compression::default());
    encoder.write_all(data)?;
    Ok(encoder.finish()?)
}

struct LimitedWriter<W> {
    inner: W,
    remaining: u64,
}

impl<W: Write> Write for LimitedWriter<W> {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        if bytes.len() as u64 > self.remaining {
            return Err(io::Error::other("directory archive exceeds transfer limit"));
        }
        let written = self.inner.write(bytes)?;
        self.remaining -= written as u64;
        Ok(written)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.inner.flush()
    }
}

fn archive_directory(root: &Path, recurse: bool) -> Result<(Vec<u8>, u64, u64)> {
    let writer = LimitedWriter {
        inner: Vec::new(),
        remaining: MAX_FILE_BYTES,
    };
    let mut builder = Builder::new(writer);
    let mut read_files = 0;
    let mut unreadable = 0;
    let root_name = root
        .file_name()
        .unwrap_or_else(|| std::ffi::OsStr::new("root"));
    append_directory(
        &mut builder,
        root,
        root,
        root_name,
        recurse,
        &mut read_files,
        &mut unreadable,
    )?;
    builder.finish()?;
    let tar_data = builder.into_inner()?.inner;
    // Go's directory response contains a gzip-compressed tar archive, and
    // Download.Encoder adds a second gzip layer around the response data.
    Ok((gzip_bytes(&tar_data)?, read_files, unreadable))
}

fn append_directory(
    builder: &mut Builder<LimitedWriter<Vec<u8>>>,
    root: &Path,
    current: &Path,
    root_name: &std::ffi::OsStr,
    recurse: bool,
    read_files: &mut u64,
    unreadable: &mut u64,
) -> Result<()> {
    let mut entries = Vec::new();
    for entry in fs::read_dir(current)? {
        if entries.len() >= 10_000 {
            return Err("directory has too many entries".into());
        }
        entries.push(entry?);
    }
    entries.sort_by_key(|entry| entry.file_name());
    for entry in entries {
        let path = entry.path();
        let metadata = fs::symlink_metadata(&path)?;
        if metadata.file_type().is_symlink() {
            *unreadable += 1;
            continue;
        }
        let relative = path.strip_prefix(root)?;
        let archive_name = Path::new(root_name).join(relative);
        if metadata.is_dir() {
            builder.append_dir(&archive_name, &path)?;
            if recurse {
                append_directory(
                    builder, root, &path, root_name, recurse, read_files, unreadable,
                )?;
            }
        } else if metadata.is_file() {
            let mut file = File::open(&path)?;
            builder.append_file(&archive_name, &mut file)?;
            *read_files += 1;
        } else {
            *unreadable += 1;
        }
    }
    Ok(())
}

fn read_file(path: &Path, max_bytes: i64, max_lines: i64) -> Result<Vec<u8>> {
    let mut file = File::open(path)?;
    let size = file.metadata()?.len();
    let tail_window = max_bytes == 0 && max_lines < 0 && size > MAX_FILE_BYTES;
    let limit = if max_bytes < 0 {
        let tail = max_bytes.unsigned_abs().min(size);
        if tail > MAX_FILE_BYTES {
            return Err("file exceeds transfer limit".into());
        }
        file.seek(SeekFrom::Start(size - tail))?;
        tail
    } else if max_bytes > 0 {
        (max_bytes as u64).min(MAX_FILE_BYTES)
    } else {
        if tail_window {
            file.seek(SeekFrom::Start(size - MAX_FILE_BYTES))?;
        }
        MAX_FILE_BYTES
    };
    let mut data = Vec::new();
    file.take(limit + 1).read_to_end(&mut data)?;
    if data.len() as u64 > limit {
        if max_bytes > 0 && limit == max_bytes as u64 {
            data.truncate(limit as usize);
        } else if max_lines > 0 && max_bytes == 0 {
            data.truncate(limit as usize);
        } else {
            return Err("file exceeds transfer limit".into());
        }
    }
    if max_lines != 0 {
        let mut lines: Vec<&[u8]> = data.split_inclusive(|byte| *byte == b'\n').collect();
        // Go's ReadBytes loop keeps the final empty line after a trailing LF.
        if data.ends_with(b"\n") {
            lines.push(&[]);
        }
        let count = max_lines.unsigned_abs().min(lines.len() as u64) as usize;
        if tail_window && count == lines.len() {
            return Err("tail lines exceed transfer limit".into());
        }
        if max_bytes == 0 && max_lines > 0 && count < max_lines as usize && size > MAX_FILE_BYTES {
            return Err("head lines exceed transfer limit".into());
        }
        let selected = if max_lines > 0 {
            &lines[..count]
        } else {
            &lines[lines.len() - count..]
        };
        data = selected.concat();
    }
    Ok(data)
}

fn upload(request: &Message<'_>) -> Vec<u8> {
    let mut out = Vec::new();
    let raw_path = match request.string(1) {
        Ok("") => ".",
        Ok(value) => value,
        Err(error) => {
            error_response(&mut out, error.as_ref());
            return out;
        }
    };
    let mut path = match absolute(Path::new(raw_path)) {
        Ok(path) => path,
        Err(error) => {
            error_response(&mut out, error.as_ref());
            return out;
        }
    };
    let is_directory = request.bool(6);
    if !is_directory && path.is_dir() {
        let file_name = match request.string(5) {
            Ok(name)
                if !name.is_empty()
                    && Path::new(name).file_name().is_some_and(|part| part == name) =>
            {
                name
            }
            _ => {
                error_response(
                    &mut out,
                    &"upload requires a file name for a directory target",
                );
                return out;
            }
        };
        path.push(file_name);
    }
    wire::put_string(&mut out, 1, &path_text(&path));
    let data = request.bytes(3).unwrap_or_default();
    let decoded = match request.string(2) {
        Ok("gzip") => {
            let mut decoder = GzDecoder::new(data);
            let mut out = Vec::new();
            match decoder
                .by_ref()
                .take(MAX_FILE_BYTES + 1)
                .read_to_end(&mut out)
            {
                Ok(_) if out.len() as u64 <= MAX_FILE_BYTES => Ok(out),
                Ok(_) => Err("upload exceeds transfer limit".into()),
                Err(error) => Err(error.into()),
            }
        }
        Ok("") if data.len() as u64 <= MAX_FILE_BYTES => Ok(data.to_vec()),
        Ok("") => Err("upload exceeds transfer limit".into()),
        Ok(_) => Err("unsupported upload encoder".into()),
        Err(error) => Err(error),
    };
    if is_directory {
        match decoded.and_then(|data| extract_directory(&path, &data, request.bool(7))) {
            Ok((written, skipped)) => {
                wire::put_number(&mut out, 2, written);
                wire::put_number(&mut out, 3, skipped);
            }
            Err(error) => {
                wire::put_number(&mut out, 3, 1);
                error_response(&mut out, error.as_ref());
            }
        }
        return out;
    }
    match decoded.and_then(|data| {
        let mut file = if request.bool(7) {
            OpenOptions::new()
                .create(true)
                .write(true)
                .truncate(true)
                .open(&path)?
        } else {
            OpenOptions::new()
                .create_new(true)
                .write(true)
                .open(&path)?
        };
        file.write_all(&data)?;
        Ok::<(), Box<dyn std::error::Error + Send + Sync>>(())
    }) {
        Ok(()) => wire::put_number(&mut out, 2, 1),
        Err(error) => {
            wire::put_number(&mut out, 3, 1);
            error_response(&mut out, error.as_ref());
        }
    }
    out
}

fn safe_archive_path(path: &Path) -> Result<PathBuf> {
    let mut safe = PathBuf::new();
    for component in path.components() {
        match component {
            Component::Normal(part) => safe.push(part),
            Component::CurDir => {}
            _ => return Err("archive entry escapes upload directory".into()),
        }
    }
    if safe.as_os_str().is_empty() {
        return Err("empty archive entry path".into());
    }
    Ok(safe)
}

fn ensure_safe_directory(root: &Path, relative: &Path) -> Result<PathBuf> {
    let mut destination = root.to_path_buf();
    for component in relative.components() {
        let Component::Normal(part) = component else {
            return Err("archive entry escapes upload directory".into());
        };
        destination.push(part);
        match fs::symlink_metadata(&destination) {
            Ok(metadata) if metadata.file_type().is_symlink() => {
                return Err("archive entry traverses a symlink".into());
            }
            Ok(metadata) if !metadata.is_dir() => {
                return Err("archive entry parent is not a directory".into());
            }
            Ok(_) => {}
            Err(error) if error.kind() == io::ErrorKind::NotFound => fs::create_dir(&destination)?,
            Err(error) => return Err(error.into()),
        }
    }
    Ok(destination)
}

fn extract_directory(root: &Path, data: &[u8], overwrite: bool) -> Result<(u64, u64)> {
    fs::create_dir_all(root)?;
    if !fs::symlink_metadata(root)?.is_dir() {
        return Err("upload destination is not a directory".into());
    }
    let mut archive = Archive::new(data);
    let mut written = 0;
    let mut skipped = 0;
    for entry in archive.entries()? {
        let mut entry = entry?;
        let relative = safe_archive_path(&entry.path()?)?;
        let parent = relative.parent().unwrap_or(Path::new(""));
        let directory = ensure_safe_directory(root, parent)?;
        let destination = directory.join(relative.file_name().ok_or("empty archive file name")?);
        let kind = entry.header().entry_type();
        if kind.is_dir() {
            ensure_safe_directory(root, &relative)?;
        } else if kind.is_file() {
            if entry.size() > MAX_FILE_BYTES {
                return Err("archive file exceeds transfer limit".into());
            }
            match fs::symlink_metadata(&destination) {
                Ok(metadata) if metadata.file_type().is_symlink() => {
                    return Err("archive entry replaces a symlink".into());
                }
                Ok(_) if !overwrite => {
                    skipped += 1;
                    continue;
                }
                Ok(metadata) if !metadata.is_file() => {
                    return Err("archive entry replaces a non-file".into());
                }
                Ok(_) => {}
                Err(error) if error.kind() == io::ErrorKind::NotFound => {}
                Err(error) => return Err(error.into()),
            }
            let mut file = if overwrite {
                OpenOptions::new()
                    .create(true)
                    .write(true)
                    .truncate(true)
                    .open(&destination)?
            } else {
                OpenOptions::new()
                    .create_new(true)
                    .write(true)
                    .open(&destination)?
            };
            io::copy(&mut entry, &mut file)?;
            written += 1;
        } else {
            return Err("unsupported archive entry type".into());
        }
    }
    Ok((written, skipped))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn file_round_trip_and_errors() {
        let base = std::env::temp_dir().join(format!("zerg-fs-{}", std::process::id()));
        let _ = fs::remove_dir_all(&base);
        fs::create_dir(&base).expect("test directory");
        let path = base.join("sample.txt");
        let mut request = Vec::new();
        wire::put_string(&mut request, 1, &path_text(&path));
        wire::put_string(&mut request, 2, "gzip");
        let mut gzip = GzEncoder::new(Vec::new(), Compression::default());
        gzip.write_all(b"hello\nworld\n").expect("encode fixture");
        wire::put_bytes(&mut request, 3, &gzip.finish().expect("finish fixture"));
        let (_, upload) = handle(wire::MSG_UPLOAD_REQ, &request)
            .expect("upload")
            .expect("handler");
        assert_eq!(
            Message::parse(&upload).expect("upload response").number(2),
            1
        );
        assert_eq!(fs::read(&path).expect("uploaded file"), b"hello\nworld\n");

        let mut file_request = Vec::new();
        wire::put_string(&mut file_request, 1, &path_text(&path));
        let (_, download) = handle(wire::MSG_DOWNLOAD_REQ, &file_request)
            .expect("download")
            .expect("handler");
        let response = Message::parse(&download).expect("download response");
        assert_eq!(response.number(8), 1);
        let mut unzipped = Vec::new();
        GzDecoder::new(response.bytes(6).expect("download data"))
            .read_to_end(&mut unzipped)
            .expect("decompress download");
        assert_eq!(unzipped, b"hello\nworld\n");
        assert_eq!(read_file(&path, 5, 0).expect("head bytes"), b"hello");
        assert_eq!(read_file(&path, -6, 0).expect("tail bytes"), b"world\n");
        assert_eq!(read_file(&path, 0, -2).expect("tail lines"), b"world\n");

        wire::put_number(&mut file_request, 2, 1);
        let (_, unsupported) = handle(wire::MSG_DOWNLOAD_REQ, &file_request)
            .expect("offset download")
            .expect("handler");
        assert!(Message::parse(&unsupported)
            .expect("offset response")
            .bytes(9)
            .is_some());
        let large = base.join("large-sparse.txt");
        let mut sparse = File::create(&large).expect("sparse file");
        sparse.set_len(MAX_FILE_BYTES + 16).expect("sparse length");
        sparse.seek(SeekFrom::End(-5)).expect("seek to tail");
        sparse.write_all(b"tail\n").expect("write tail");
        assert_eq!(
            read_file(&large, -5, 0).expect("large file tail"),
            b"tail\n"
        );

        let local_edit = b"edited after the first upload\n";
        fs::write(&path, local_edit).expect("edit existing file");
        let (_, conflict) = handle(wire::MSG_UPLOAD_REQ, &request)
            .expect("duplicate upload")
            .expect("handler");
        let response = Message::parse(&conflict).expect("conflict response");
        assert_eq!(response.number(3), 1);
        assert!(!Message::parse(response.bytes(9).expect("response error"))
            .expect("error")
            .string(1)
            .expect("message")
            .is_empty());
        assert_eq!(fs::read(&path).expect("preserved file"), local_edit);
        fs::remove_dir_all(&base).expect("cleanup");
    }

    #[test]
    fn directory_operations_and_listing() {
        let base = std::env::temp_dir().join(format!("zerg-fs-list-{}", std::process::id()));
        let _ = fs::remove_dir_all(&base);
        let subdir = base.join("subdir");
        let mut request = Vec::new();
        wire::put_string(&mut request, 1, &path_text(&subdir));
        let (_, created) = handle(wire::MSG_MKDIR_REQ, &request)
            .expect("mkdir")
            .expect("handler");
        assert!(Message::parse(&created)
            .expect("mkdir response")
            .bytes(9)
            .is_none());
        assert!(subdir.is_dir());

        let mut ls_request = Vec::new();
        wire::put_string(&mut ls_request, 1, &path_text(&base));
        let (_, listing) = handle(wire::MSG_LS_REQ, &ls_request)
            .expect("ls")
            .expect("handler");
        let listing = Message::parse(&listing).expect("listing response");
        assert!(listing.bool(2));
        assert!(listing
            .bytes_all(3)
            .iter()
            .any(|entry| Message::parse(entry)
                .expect("file info")
                .string(1)
                .expect("name")
                == "subdir"));

        wire::put_number(&mut request, 2, 1);
        let (_, removed) = handle(wire::MSG_RM_REQ, &request)
            .expect("rm")
            .expect("handler");
        assert!(Message::parse(&removed)
            .expect("rm response")
            .bytes(9)
            .is_none());
        assert!(!subdir.exists());
        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;
            let target = base.join("target");
            fs::create_dir(&target).expect("target directory");
            let link = base.join("dir-link");
            symlink(&target, &link).expect("directory symlink");
            let mut link_request = Vec::new();
            wire::put_string(&mut link_request, 1, &path_text(&link));
            wire::put_number(&mut link_request, 2, 1);
            let (_, removed_link) = handle(wire::MSG_RM_REQ, &link_request)
                .expect("remove directory symlink")
                .expect("handler");
            assert!(Message::parse(&removed_link)
                .expect("symlink response")
                .bytes(9)
                .is_none());
            assert!(!link.exists());
            assert!(target.is_dir());
        }
        fs::remove_dir_all(&base).expect("cleanup");
    }

    #[test]
    fn refuses_volume_root_with_parent_segments() {
        let root = std::env::current_dir()
            .expect("current directory")
            .ancestors()
            .last()
            .expect("volume root")
            .to_path_buf();
        let canonical_root = fs::canonicalize(&root).expect("canonical volume root");
        for path in [root.clone(), root.join("..")] {
            assert_eq!(
                fs::canonicalize(&path).expect("canonical root"),
                canonical_root
            );
            let mut request = Vec::new();
            wire::put_string(&mut request, 1, &path_text(&path));
            let (_, response) = handle(wire::MSG_RM_REQ, &request)
                .expect("remove request")
                .expect("remove handler");
            let response = Message::parse(&response).expect("remove response");
            let error = Message::parse(response.bytes(9).expect("root removal error"))
                .expect("response error");
            assert_eq!(
                error.string(1).expect("error text"),
                "refusing to remove volume root without force"
            );
        }
    }

    #[test]
    fn directory_tar_round_trip_and_archive_guards() {
        let base = std::env::temp_dir().join(format!("zerg-fs-archive-{}", std::process::id()));
        let _ = fs::remove_dir_all(&base);
        let root = base.join("known");
        fs::create_dir_all(root.join("nested")).expect("source directories");
        fs::write(root.join("seed.txt"), b"seed\n").expect("seed file");
        fs::write(root.join("nested/child.txt"), b"child\n").expect("child file");

        let mut request = Vec::new();
        wire::put_string(&mut request, 1, &path_text(&root));
        wire::put_number(&mut request, 4, 1);
        let (_, download) = handle(wire::MSG_DOWNLOAD_REQ, &request)
            .expect("directory download")
            .expect("handler");
        let response = Message::parse(&download).expect("directory response");
        assert!(response.bool(7));
        assert_eq!(response.number(8), 2);
        let mut inner_gzip = Vec::new();
        GzDecoder::new(response.bytes(6).expect("download data"))
            .read_to_end(&mut inner_gzip)
            .expect("outer gzip");

        let destination = base.join("upload");
        let mut upload_request = Vec::new();
        wire::put_string(&mut upload_request, 1, &path_text(&destination));
        wire::put_string(&mut upload_request, 2, "gzip");
        wire::put_bytes(&mut upload_request, 3, &inner_gzip);
        wire::put_number(&mut upload_request, 6, 1);
        let (_, upload) = handle(wire::MSG_UPLOAD_REQ, &upload_request)
            .expect("directory upload")
            .expect("handler");
        assert_eq!(
            Message::parse(&upload).expect("upload response").number(2),
            2
        );
        assert_eq!(
            fs::read(destination.join("known/seed.txt")).expect("uploaded seed"),
            b"seed\n"
        );
        assert_eq!(
            fs::read(destination.join("known/nested/child.txt")).expect("uploaded child"),
            b"child\n"
        );

        let seed = destination.join("known/seed.txt");
        let child = destination.join("known/nested/child.txt");
        let local_seed = b"edited seed\n";
        let local_child = b"edited child\n";
        fs::write(&seed, local_seed).expect("edit existing seed");
        fs::write(&child, local_child).expect("edit existing child");
        let (_, duplicate) = handle(wire::MSG_UPLOAD_REQ, &upload_request)
            .expect("duplicate directory upload")
            .expect("handler");
        assert_eq!(
            Message::parse(&duplicate)
                .expect("duplicate response")
                .number(3),
            2
        );
        assert_eq!(fs::read(&seed).expect("preserved seed"), local_seed);
        assert_eq!(fs::read(&child).expect("preserved child"), local_child);
        assert!(safe_archive_path(Path::new("../escape")).is_err());
        assert!(safe_archive_path(Path::new("/absolute")).is_err());
        let mut malicious = Vec::new();
        {
            let mut builder = Builder::new(&mut malicious);
            let mut header = tar::Header::new_gnu();
            header.set_path("safe.txt").expect("safe fixture path");
            header.set_size(1);
            header.set_cksum();
            builder.append(&header, &b"x"[..]).expect("fixture entry");
            builder.finish().expect("fixture archive");
        }
        malicious[..100].fill(0);
        malicious[..13].copy_from_slice(b"../escape.txt");
        malicious[148..156].fill(b' ');
        let checksum: u32 = malicious[..512].iter().map(|byte| u32::from(*byte)).sum();
        malicious[148..156].copy_from_slice(format!("{checksum:06o}\0 ").as_bytes());
        assert!(extract_directory(&destination, &malicious, true).is_err());
        assert!(!base.join("escape.txt").exists());
        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;
            let outside = base.join("outside");
            fs::create_dir(&outside).expect("outside directory");
            symlink(&outside, destination.join("link")).expect("symlink fixture");
            assert!(ensure_safe_directory(&destination, Path::new("link/child")).is_err());
            assert!(!outside.join("child").exists());
        }
        let mut writer = LimitedWriter {
            inner: Vec::new(),
            remaining: 4,
        };
        assert!(writer.write_all(b"12345").is_err());
        fs::remove_dir_all(&base).expect("cleanup");
    }
}
