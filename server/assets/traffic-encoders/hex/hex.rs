use std::alloc::{alloc, dealloc, Layout};
use std::slice;

fn encode(input: &[u8]) -> Vec<u8> {
    let mut output: Vec<u8> = vec![0; input.len() * 2];
    hex::encode_to_slice(input, &mut output).unwrap();
    return output;
}

fn decode(input: &[u8]) -> Vec<u8> {
    let mut output: Vec<u8> = vec![0; input.len() / 2];
    hex::decode_to_slice(input, &mut output).unwrap();
    return output;
}

/// WebAssembly export that accepts a string (linear memory offset, byteCount)
/// and returns a pointer/size pair packed into a u64.
///
/// Note: The return value is leaked to the caller, so it must call
/// [`deallocate`] when finished.
/// Note: This uses a u64 instead of two result values for compatibility with
/// WebAssembly 1.0.
#[cfg_attr(all(target_arch = "wasm32"), export_name = "encode")]
#[no_mangle]
pub unsafe extern "C" fn _encode(ptr: u32, len: u32) -> u64 {
    let input = slice::from_raw_parts_mut(ptr as *mut u8, len as usize);
    let output = encode(input);
    let (ptr, len) = (output.as_ptr(), output.len());
    // Note: This changes ownership of the pointer to the external caller. If
    // we didn't call forget, the caller would read back a corrupt value. Since
    // we call forget, the caller must deallocate externally to prevent leaks.
    std::mem::forget(output);
    return ((ptr as u64) << 32) | len as u64;
}

/// WebAssembly export that accepts a string (linear memory offset, byteCount)
/// and returns a pointer/size pair packed into a u64.
///
/// Note: The return value is leaked to the caller, so it must call
/// [`deallocate`] when finished.
/// Note: This uses a u64 instead of two result values for compatibility with
/// WebAssembly 1.0.
#[cfg_attr(all(target_arch = "wasm32"), export_name = "decode")]
#[no_mangle]
pub unsafe extern "C" fn _decode(ptr: u32, len: u32) -> u64 {
    let input = slice::from_raw_parts_mut(ptr as *mut u8, len as usize);

    let output = decode(input);
    let (ptr, len) = (output.as_ptr(), output.len());
    // Note: This changes ownership of the pointer to the external caller. If
    // we didn't call forget, the caller would read back a corrupt value. Since
    // we call forget, the caller must deallocate externally to prevent leaks.
    std::mem::forget(output);
    return ((ptr as u64) << 32) | len as u64;
}

/// WebAssembly export that allocates a pointer (linear memory offset) that can
/// be used for a string.
///
/// This is an ownership transfer, which means the caller must call
/// [`deallocate`] when finished.
#[cfg_attr(all(target_arch = "wasm32"), export_name = "malloc")]
#[no_mangle]
pub extern "C" fn _allocate(size: u32) -> *mut u8 {
    unsafe {
        let ptr = allocate(size as usize);
        return ptr;
    }
}

/// Allocates size bytes and leaks the pointer where they start.
unsafe fn allocate(size: usize) -> *mut u8 {
    let layout = Layout::from_size_align(size, std::mem::align_of::<u8>()).expect("Bad layout");
    let ptr = alloc(layout);
    return ptr;
}

/// WebAssembly export that deallocates a pointer of the given size (linear
/// memory offset, byteCount) allocated by [`allocate`].
#[cfg_attr(all(target_arch = "wasm32"), export_name = "free")]
#[no_mangle]
pub unsafe extern "C" fn _deallocate(ptr: u32, size: u32) {
    let layout =
        Layout::from_size_align(size as usize, std::mem::align_of::<u8>()).expect("Bad layout");
    dealloc(ptr as *mut u8, layout);
}

#[global_allocator]
static ALLOC: wee_alloc::WeeAlloc = wee_alloc::WeeAlloc::INIT;
