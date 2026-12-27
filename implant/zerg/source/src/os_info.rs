#[cfg(any(target_os = "linux", target_os = "macos"))]
use std::process::Command;

use purecrypto::hash::sha256;

pub fn version() -> String {
    #[cfg(target_os = "linux")]
    {
        return linux_version();
    }
    #[cfg(target_os = "macos")]
    {
        return macos_version();
    }
    #[cfg(target_os = "windows")]
    {
        return windows_version();
    }
    #[cfg(not(any(target_os = "linux", target_os = "macos", target_os = "windows")))]
    {
        std::env::consts::OS.to_string()
    }
}

pub fn hostname() -> String {
    #[cfg(target_os = "windows")]
    {
        windows_computer_name()
            .or_else(|| std::env::var("COMPUTERNAME").ok())
            .unwrap_or_default()
    }
    #[cfg(unix)]
    {
        unix_hostname()
            .or_else(|| std::env::var("HOSTNAME").ok())
            .unwrap_or_default()
    }
    #[cfg(not(any(unix, target_os = "windows")))]
    {
        std::env::var("HOSTNAME").unwrap_or_default()
    }
}

pub fn username() -> String {
    #[cfg(target_os = "windows")]
    {
        windows_user_name()
            .or_else(|| std::env::var("USERNAME").ok())
            .unwrap_or_default()
    }
    #[cfg(unix)]
    {
        unix_username()
            .or_else(|| std::env::var("USER").ok())
            .unwrap_or_else(|| unsafe { libc::geteuid() }.to_string())
    }
    #[cfg(not(any(unix, target_os = "windows")))]
    {
        std::env::var("USER").unwrap_or_default()
    }
}

/// The registration UUID identifies the host across reconnects. Use the same
/// machine identifiers as the Go implant when available. The fallback stays
/// stable for this implant on a host without a readable machine identifier.
pub fn host_uuid(fallback_secret: &str) -> String {
    system_host_uuid().unwrap_or_else(|| {
        let material = format!("zerg-host-uuid-v1\0{}\0{}", hostname(), fallback_secret);
        let digest = sha256(material.as_bytes());
        format_uuid_bytes(&digest[..16])
    })
}

#[cfg(unix)]
fn unix_hostname() -> Option<String> {
    let mut bytes = [0_u8; 256];
    if unsafe { libc::gethostname(bytes.as_mut_ptr().cast(), bytes.len()) } != 0 {
        return None;
    }
    let end = bytes
        .iter()
        .position(|byte| *byte == 0)
        .unwrap_or(bytes.len());
    let name = String::from_utf8_lossy(&bytes[..end]).into_owned();
    (!name.is_empty()).then_some(name)
}

#[cfg(unix)]
fn unix_username() -> Option<String> {
    let uid = unsafe { libc::geteuid() };
    let mut account: libc::passwd = unsafe { std::mem::zeroed() };
    let mut result: *mut libc::passwd = std::ptr::null_mut();
    let mut buffer = vec![0_u8; 4096];
    loop {
        let status = unsafe {
            libc::getpwuid_r(
                uid,
                &mut account,
                buffer.as_mut_ptr().cast(),
                buffer.len(),
                &mut result,
            )
        };
        if status == libc::ERANGE && buffer.len() < 1 << 20 {
            buffer.resize(buffer.len() * 2, 0);
            continue;
        }
        if status != 0 || result.is_null() || account.pw_name.is_null() {
            return None;
        }
        let name = unsafe { std::ffi::CStr::from_ptr(account.pw_name) }
            .to_string_lossy()
            .into_owned();
        return (!name.is_empty()).then_some(name);
    }
}

#[cfg(target_os = "windows")]
fn windows_computer_name() -> Option<String> {
    use windows_sys::Win32::System::WindowsProgramming::GetComputerNameW;

    let mut buffer = [0_u16; 256];
    let mut length = buffer.len() as u32;
    if unsafe { GetComputerNameW(buffer.as_mut_ptr(), &mut length) } == 0 {
        return None;
    }
    String::from_utf16(&buffer[..length as usize])
        .ok()
        .filter(|name| !name.is_empty())
}

#[cfg(target_os = "windows")]
fn windows_user_name() -> Option<String> {
    use windows_sys::Win32::System::WindowsProgramming::GetUserNameW;

    let mut buffer = [0_u16; 512];
    let mut length = buffer.len() as u32;
    if unsafe { GetUserNameW(buffer.as_mut_ptr(), &mut length) } == 0 {
        return None;
    }
    let end = buffer
        .iter()
        .position(|unit| *unit == 0)
        .unwrap_or(length as usize);
    String::from_utf16(&buffer[..end])
        .ok()
        .filter(|name| !name.is_empty())
}

#[cfg(target_os = "linux")]
fn system_host_uuid() -> Option<String> {
    ["/etc/machine-id", "/var/lib/dbus/machine-id"]
        .into_iter()
        .filter_map(|path| std::fs::read_to_string(path).ok())
        .find_map(|value| canonical_uuid(&value))
}

#[cfg(target_os = "macos")]
fn system_host_uuid() -> Option<String> {
    let mut bytes = [0_u8; 16];
    let timeout = libc::timespec {
        tv_sec: 5,
        tv_nsec: 0,
    };
    if unsafe { libc::gethostuuid(bytes.as_mut_ptr(), &timeout) } != 0
        || bytes.iter().all(|byte| *byte == 0)
    {
        return None;
    }
    Some(format_uuid_bytes(&bytes))
}

#[cfg(target_os = "windows")]
fn system_host_uuid() -> Option<String> {
    use windows_sys::Win32::System::Registry::{RegGetValueW, HKEY_LOCAL_MACHINE, RRF_RT_REG_SZ};

    let subkey: Vec<u16> = "SYSTEM\\HardwareConfig\0".encode_utf16().collect();
    let value: Vec<u16> = "LastConfig\0".encode_utf16().collect();
    let mut buffer = [0_u16; 64];
    let mut size = std::mem::size_of_val(&buffer) as u32;
    let status = unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
            subkey.as_ptr(),
            value.as_ptr(),
            RRF_RT_REG_SZ,
            std::ptr::null_mut(),
            buffer.as_mut_ptr().cast(),
            &mut size,
        )
    };
    if status != 0 {
        return None;
    }
    let end = buffer
        .iter()
        .position(|unit| *unit == 0)
        .unwrap_or(size as usize / 2);
    canonical_uuid(&String::from_utf16(&buffer[..end]).ok()?)
}

#[cfg(not(any(target_os = "linux", target_os = "macos", target_os = "windows")))]
fn system_host_uuid() -> Option<String> {
    None
}

pub(crate) fn canonical_uuid(value: &str) -> Option<String> {
    let value = value.trim();
    let value = if let Some(inner) = value.strip_prefix('{') {
        inner.strip_suffix('}')?
    } else {
        value
    };
    if value.len() != 32
        && (value.len() != 36
            || ![8, 13, 18, 23]
                .into_iter()
                .all(|index| value.as_bytes()[index] == b'-'))
    {
        return None;
    }
    let compact: String = value
        .chars()
        .filter(|character| *character != '-')
        .collect();
    if compact.len() != 32
        || !compact.bytes().all(|byte| byte.is_ascii_hexdigit())
        || compact.bytes().all(|byte| byte == b'0')
    {
        return None;
    }
    let compact = compact.to_ascii_lowercase();
    Some(format!(
        "{}-{}-{}-{}-{}",
        &compact[..8],
        &compact[8..12],
        &compact[12..16],
        &compact[16..20],
        &compact[20..]
    ))
}

pub(crate) fn format_uuid_bytes(bytes: &[u8]) -> String {
    let hex = crate::wire::encode_hex(bytes);
    format!(
        "{}-{}-{}-{}-{}",
        &hex[..8],
        &hex[8..12],
        &hex[12..16],
        &hex[16..20],
        &hex[20..]
    )
}

#[cfg(target_os = "windows")]
#[repr(C)]
struct RtlOsVersionInfoExW {
    size: u32,
    major: u32,
    minor: u32,
    build: u32,
    platform_id: u32,
    service_pack: [u16; 128],
    service_pack_major: u16,
    service_pack_minor: u16,
    suite_mask: u16,
    product_type: u8,
    reserved: u8,
}

#[cfg(target_os = "windows")]
#[link(name = "ntdll")]
extern "system" {
    fn RtlGetVersion(info: *mut RtlOsVersionInfoExW) -> i32;
}

#[cfg(target_os = "windows")]
fn windows_version() -> String {
    let mut info = RtlOsVersionInfoExW {
        size: std::mem::size_of::<RtlOsVersionInfoExW>() as u32,
        major: 0,
        minor: 0,
        build: 0,
        platform_id: 0,
        service_pack: [0; 128],
        service_pack_major: 0,
        service_pack_minor: 0,
        suite_mask: 0,
        product_type: 0,
        reserved: 0,
    };
    // RtlGetVersion reports the actual kernel version without the application
    // manifest requirement imposed by the older GetVersionEx API.
    if unsafe { RtlGetVersion(&mut info) } != 0 {
        return format!("Windows {}", std::env::consts::ARCH);
    }
    let name = windows_name(info.major, info.minor, info.build, info.product_type);
    let service_pack = if info.service_pack_major > 0 {
        format!(" Service Pack {}", info.service_pack_major)
    } else {
        String::new()
    };
    format!(
        "{name}{service_pack} build {} {}",
        info.build,
        std::env::consts::ARCH
    )
}

#[cfg(target_os = "windows")]
fn windows_name(major: u32, minor: u32, build: u32, product_type: u8) -> &'static str {
    let workstation = product_type == 1;
    match (major, minor, workstation) {
        (10, _, true) if build >= 22_000 => "Windows 11",
        (10, _, true) => "Windows 10",
        (10, _, false) if build >= 26_100 => "Windows Server 2025",
        (10, _, false) if build >= 20_348 => "Windows Server 2022",
        (10, _, false) if build >= 17_763 => "Windows Server 2019",
        (10, _, false) => "Windows Server 2016",
        (6, 3, true) => "Windows 8.1",
        (6, 3, false) => "Windows Server 2012 R2",
        (6, 2, true) => "Windows 8",
        (6, 2, false) => "Windows Server 2012",
        (6, 1, true) => "Windows 7",
        (6, 1, false) => "Windows Server 2008 R2",
        (6, 0, true) => "Windows Vista",
        (6, 0, false) => "Windows Server 2008",
        (_, _, true) => "Windows",
        _ => "Windows Server",
    }
}

#[cfg(target_os = "linux")]
fn linux_version() -> String {
    let release = ["/etc/os-release", "/usr/lib/os-release"]
        .iter()
        .filter_map(|path| std::fs::read_to_string(path).ok())
        .find_map(|contents| os_release_name(&contents))
        .unwrap_or_else(|| "Linux".to_string());
    let kernel = std::fs::read_to_string("/proc/sys/kernel/osrelease")
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
        .or_else(|| command_output("/usr/bin/uname", &["-r"]));
    let kernel_version = command_output("/usr/bin/uname", &["-v"]);
    let kernel = [kernel.as_deref(), kernel_version.as_deref()]
        .into_iter()
        .flatten()
        .collect::<Vec<_>>()
        .join(" ");
    detailed_version(&release, Some(&kernel), std::env::consts::ARCH)
}

#[cfg(target_os = "macos")]
fn macos_version() -> String {
    let name = command_output("/usr/bin/sw_vers", &["-productName"])
        .unwrap_or_else(|| "macOS".to_string());
    let release = command_output("/usr/bin/sw_vers", &["-productVersion"]);
    let build = command_output("/usr/bin/sw_vers", &["-buildVersion"]);
    let product = match (release, build) {
        (Some(release), Some(build)) => format!("{name} {release} ({build})"),
        (Some(release), None) => format!("{name} {release}"),
        _ => name,
    };
    let kernel = command_output("/usr/bin/uname", &["-r"]);
    detailed_version(&product, kernel.as_deref(), std::env::consts::ARCH)
}

#[cfg(any(target_os = "linux", target_os = "macos"))]
fn command_output(path: &str, args: &[&str]) -> Option<String> {
    let output = Command::new(path).args(args).output().ok()?;
    if !output.status.success() {
        return None;
    }
    let value = String::from_utf8(output.stdout).ok()?;
    let value = value.trim();
    (!value.is_empty()).then(|| value.to_string())
}

#[cfg(any(target_os = "linux", target_os = "macos"))]
fn detailed_version(product: &str, kernel: Option<&str>, arch: &str) -> String {
    let mut details = product.to_string();
    if let Some(kernel) = kernel.filter(|kernel| !kernel.is_empty()) {
        details.push_str(" kernel ");
        details.push_str(kernel);
    }
    details.push(' ');
    details.push_str(match arch {
        "x86_64" => "x86_64",
        "aarch64" => "arm64",
        other => other,
    });
    details
}

#[cfg(target_os = "linux")]
fn os_release_name(contents: &str) -> Option<String> {
    let name = os_release_value(contents, "NAME");
    let version =
        os_release_value(contents, "VERSION").or_else(|| os_release_value(contents, "VERSION_ID"));
    if let (Some(name), Some(version)) = (&name, &version) {
        return Some(format!("{name} {version}"));
    }
    os_release_value(contents, "PRETTY_NAME").or(name)
}

#[cfg(target_os = "linux")]
fn os_release_value(contents: &str, key: &str) -> Option<String> {
    contents.lines().find_map(|line| {
        let (candidate, value) = line.trim().split_once('=')?;
        if candidate.trim() != key {
            return None;
        }
        let value = value.trim();
        let value = if value.len() >= 2
            && ((value.starts_with('"') && value.ends_with('"'))
                || (value.starts_with('\'') && value.ends_with('\'')))
        {
            &value[1..value.len() - 1]
        } else {
            value
        };
        let value = value
            .replace("\\$", "$")
            .replace("\\\"", "\"")
            .replace("\\'", "'")
            .replace("\\\\", "\\");
        (!value.is_empty()).then_some(value)
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalizes_machine_identifiers() {
        let compact = "0123456789abcdef0123456789abcdef";
        let canonical = "01234567-89ab-cdef-0123-456789abcdef";
        assert_eq!(canonical_uuid(compact).as_deref(), Some(canonical));
        assert_eq!(
            canonical_uuid("{01234567-89AB-CDEF-0123-456789ABCDEF}").as_deref(),
            Some(canonical)
        );
        for invalid in [
            "",
            "uninitialized",
            "00000000000000000000000000000000",
            "01234567-89abcdef-0123-456789abcdef",
        ] {
            assert!(canonical_uuid(invalid).is_none(), "accepted {invalid:?}");
        }
    }

    #[test]
    fn reads_host_identity_from_os() {
        #[cfg(unix)]
        {
            assert_eq!(hostname(), unix_hostname().expect("OS hostname"));
            assert_eq!(username(), unix_username().expect("OS account name"));
        }
        #[cfg(target_os = "windows")]
        {
            assert_eq!(
                hostname(),
                windows_computer_name().expect("OS computer name")
            );
            assert_eq!(username(), windows_user_name().expect("OS account name"));
        }
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn reads_os_release_name() {
        assert_eq!(
            os_release_name("NAME=Example\nPRETTY_NAME=\"Example Linux 1.2\"\n"),
            Some("Example Linux 1.2".to_string())
        );
        assert_eq!(
            os_release_name("NAME=Example\nVERSION=\"1.2 (Cobalt)\"\nPRETTY_NAME=\"Other\"\n"),
            Some("Example 1.2 (Cobalt)".to_string())
        );
        assert_eq!(
            os_release_name("NAME=Example\n"),
            Some("Example".to_string())
        );
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn formats_full_version() {
        assert_eq!(
            detailed_version("Example Linux 1.2", Some("6.1.0"), "x86_64"),
            "Example Linux 1.2 kernel 6.1.0 x86_64"
        );
        assert_eq!(detailed_version("macOS", None, "aarch64"), "macOS arm64");
    }

    #[cfg(target_os = "windows")]
    #[test]
    fn names_windows_builds() {
        assert_eq!(windows_name(10, 0, 22_631, 1), "Windows 11");
        assert_eq!(windows_name(10, 0, 20_348, 3), "Windows Server 2022");
    }
}
