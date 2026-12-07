// Additional lints and valid look-alikes (must match rustc line:col exactly).
#![allow(dead_code, unused_variables, unused_imports)]
#![deny(
    invalid_doc_attributes,
    unknown_or_malformed_diagnostic_attributes,
    unused_import_braces,
    redundant_imports,
    non_shorthand_field_patterns,
    c_void_returns,
    function_casts_as_integer,
    trivial_numeric_casts,
    ambiguous_negative_literals,
    unconditional_recursion,
    for_loops_over_fallibles,
    map_unit_fn,
    irrefutable_let_patterns,
    overlapping_range_endpoints,
    non_contiguous_range_endpoints,
    meta_variable_misuse,
    unused_macros,
    unused_macro_rules,
    dyn_drop,
    missing_copy_implementations,
    unused_parens,
    unused_must_use
)]

use std::ffi::c_void;
use std::mem::ManuallyDrop;
use std::ptr;
use std::sync::Mutex;

// --- Doc, Diagnostic & Linkage lints ---
#[no_mangle]
pub const NO_MANGLE_CONST: usize = 1;

#[no_mangle]
pub fn generic_no_mangle<T>(_x: T) {}

#[export_name = "gen_exp"]
pub fn generic_export<T>(_x: T) {}

#[doc(unknown_sub)]
fn bad_doc_attr() {}

#[diagnostic::unknown_attr]
trait BadDiagAttr {}

#[diagnostic::on_unimplemented(message = "missing {nope}")]
trait BadDiagFmt {}

// Valid look-alikes (must be accepted):
#[doc(alias = "DifferentAlias")]
struct OkDocAlias;

#[diagnostic::on_unimplemented(message = "for `{Self}` and `{T}`")]
trait OkDiagFmt<T> {}

// --- Macro lints ---
#[allow(unused_macros)]
macro_rules! misuse_mac {
    ($($i:ident)+) => {
        $($i)*
    };
}

macro_rules! unused_mac {
    () => {};
}

macro_rules! partial_mac {
    (a) => { 1 };
    (b) => { 2 };
}

// Valid macro look-alike:
macro_rules! ok_mac {
    ($($x:ident),*) => {
        $(let _ = stringify!($x);)*
    };
}

// --- Import lints ---
mod imports_mod {
    #[derive(Clone, Copy)]
    pub struct A;
    #[derive(Clone, Copy)]
    pub struct B;
}
use crate::imports_mod::{A};
use std::convert::TryFrom;
// Valid import look-alike:
use crate::imports_mod::{self as im, B};

fn bad_c_void() -> c_void {
    loop {}
}
// Valid c_void pointer return:
fn ok_c_void_ptr() -> *const c_void {
    ptr::null()
}

pub struct CouldBeCopy {
    pub x: i32,
}
// Valid look-alikes (must NOT trigger missing_copy_implementations):
#[non_exhaustive]
pub struct NonExhaustiveStruct {
    pub x: i32,
}
pub struct PtrWrapper {
    pub p: *const u8,
}
#[derive(Clone, Copy)]
pub struct AlreadyCopy(pub i32);

struct NonCopy;
struct Shorthand {
    x: i32,
}

fn inf_rec() {
    inf_rec();
}

fn ok_rec(b: bool) {
    if b {
        ok_rec(false);
    }
}

fn unit_fn(_: &i32) {}

fn lint_bodies() {
    let _ = partial_mac!(a);
    ok_mac!(x, y);
    let _ = A;
    let _ = B;
    let _ = im::A;
    let _ = u32::try_from(1i32);

    // Shorthand field pattern
    let Shorthand { x: x } = Shorthand { x: 1 };
    let Shorthand { x } = Shorthand { x: 1 }; // valid

    // Trivial numeric cast & function cast as integer
    let _ = 1i32 as i32;
    let _ = 1i32 as i64; // valid
    let _ = ok_rec as usize;

    // Ambiguous negative literal
    let _ = -1i32.abs();
    let _ = (-1i32).abs(); // valid

    // Undropped ManuallyDrop (non-Copy vs Copy)
    drop(ManuallyDrop::new(NonCopy));
    drop(ManuallyDrop::new(1i32)); // valid: Copy

    // let_underscore_lock (deny-by-default)
    let m = Mutex::new(0);
    let _ = m.lock();
    let _g = m.lock(); // valid: named binding

    // deref_nullptr (non-ZST vs ZST)
    unsafe {
        let _ = *ptr::null::<i32>();
        let _ = *ptr::null::<()>(); // valid: ZST
        ptr::write(ptr::null_mut::<i32>(), 1);
    }

    // for_loops_over_fallibles & map_unit_fn
    for _ in Some(1) {}
    #[allow(unused_must_use)]
    [1, 2].iter().map(unit_fn);

    // irrefutable_let_patterns
    if let x = 1 {}

    // range endpoints
    match 0u8 {
        1..=5 => {}
        5..=10 => {}
        _ => {}
    }
    match 0u8 {
        1..5 => {}
        6..=10 => {}
        _ => {}
    }

    // dyn Drop
    let _: Option<&dyn Drop> = None;

    // unused_parens & unused_must_use
    let _ = || (1 + 2);
    &42;
}

fn main() {}
