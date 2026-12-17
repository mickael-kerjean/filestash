use crate::{ffi, read};

pub fn get(key: &str) -> String {
    read(|ptr, cap| unsafe {
        ffi::env_get(key.as_ptr(), key.len() as u32, ptr, cap)
    })
}
