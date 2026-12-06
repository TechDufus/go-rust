// improper_ctypes / improper_ctypes_definitions (denied here): types that are
// not FFI-safe in extern blocks (pointees checked, Box not allowed) and in
// `extern "C" fn` definitions and fn pointer types (reported at the fn
// pointer); FFI-safe look-alikes are accepted.
#![deny(improper_ctypes, improper_ctypes_definitions)]
#![allow(dead_code)]
use std::marker::PhantomData;
struct NR(u32);
#[repr(C)] struct RC { a: u32 }
#[repr(C)] struct RArr { a: [u8; 4] }
#[repr(u8)] enum E8 { A, B }
enum EN { A, B }
#[repr(C)] enum EP { A(u32), B }
extern "C" {
    fn p1(x: *const ());
    fn p2(x: *const ((),));
    fn p3(x: *const NR);
    fn p4(x: *const u8);
    fn p5(x: &RC);
    fn p6(x: [u8; 4]);
    fn p7(x: Option<i32>);
    fn p8(x: Option<&u8>);
    fn p9(x: Option<*const u8>);
    fn p10(x: E8);
    fn p11(x: EN);
    fn p12(x: EP);
    fn p13(x: RArr);
    fn p14(x: Box<u8>);
    fn p15(x: PhantomData<u8>);
    fn p16() -> ();
    fn p17(x: ());
    fn p18(x: &String);
    fn p19(x: Vec<u8>);
    fn p20(x: *const [u8]);
    fn p21(x: bool, y: f64, z: u128);
    fn p22(x: Option<extern "C" fn()>);
    fn p23(x: Option<fn()>);
    fn p24(x: std::ptr::NonNull<u8>);
    fn p25(x: Option<std::num::NonZeroU32>);
    fn p26(x: std::mem::MaybeUninit<u8>);
    fn p27(x: *const std::ffi::c_void);
    fn p28(x: &&u8);
}
extern "C" fn d1(x: &NR) {}
extern "C" fn d2(x: [u8; 4]) {}
extern "C" fn d3(x: Option<i32>) {}
extern "C" fn d4(x: EN) {}
extern "C" fn d5(x: *const [u8]) {}
extern "C" fn d6(x: &(u8, u8)) {}
extern "C" fn d7() -> NR { NR(0) }
pub type F = extern "C" fn(&[u8], u32);
pub type G = Option<extern "C" fn(*const u8) -> i32>;
pub fn takes(f: extern "C" fn(char)) {}
// fine: the Rust ABI has no FFI-safety requirement
extern "Rust" {
    fn r(dest: &mut [u8]) -> Result<(), NR>;
}
fn main() {}
