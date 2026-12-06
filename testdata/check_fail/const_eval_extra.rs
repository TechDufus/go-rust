// Compile-time constant evaluation UB, pointer safety, validity, static
// initialization, const generic arguments, and non-const range patterns.

use std::cell::UnsafeCell;
use std::convert::Infallible;
use std::mem::{self, MaybeUninit, transmute};
use std::ptr;

// --- hint & stdlib const panics ---
const _: () = unsafe {
    std::hint::assert_unchecked(true);
    std::hint::assert_unchecked(false);
};

const unsafe fn unreach(b: bool) -> bool {
    if b { true } else { std::hint::unreachable_unchecked() }
}
const _UNREACH_OK: bool = unsafe { unreach(true) };
const _UNREACH_BAD: bool = unsafe { unreach(false) };

const _RADIX_OK: () = { let _ = u64::from_str_radix("42", 10); };
const _RADIX_BAD: () = { let _ = u64::from_str_radix("42", 1); };

const _CONJURE_OK: () = unsafe { mem::conjure_zst() };
const _CONJURE_BAD: Infallible = unsafe { mem::conjure_zst() };

// --- dangling, OOB, and freed-local pointer dereferences ---
const _DANG_ZST_OK: () = unsafe { *(42 as *const ()) };
const _DANG_RAW_OK: () = {
    let p = 42 as *const i32;
    let _ = unsafe { &raw const *p };
};
const _DANG_BAD: i32 = unsafe { *(42 as *const i32) };

const DATA: [u32; 1] = [42];
const _OOB_OK: u32 = unsafe { DATA.as_ptr().read() };
const _OOB_BAD: u32 = unsafe { DATA.as_ptr().add(1).read() };

const fn promoted_ref() -> &'static u64 { &42 }
const _PROMOTED_OK: u64 = *promoted_ref();

const fn dangling_local(x: u64) -> &'static u64 {
    unsafe { transmute(&x) }
}
const _FREED_BAD: u64 = *dangling_local(42);

// --- validity: uninit, bool, char, null ref, ptr-to-int, uninhabited, slice ---
#[repr(C)]
union U {
    u: (),
    b: u8,
    flag: bool,
    mu: MaybeUninit<u8>,
}
const _UNION_MU_OK: MaybeUninit<u8> = unsafe { U { u: () }.mu };
const _UNION_RAW_OK: U = U { b: 42 };
const _UNION_UNINIT_BAD: bool = unsafe { U { u: () }.flag };
const _UNION_BOOL_BAD: bool = unsafe { U { b: 42 }.flag };

static _TRANSMUTE_BOOL_BAD: bool = unsafe { transmute(3u8) };
const _TRANSMUTE_CHAR_OK: char = unsafe { transmute(65u32) };
const _TRANSMUTE_CHAR_BAD: char = unsafe { transmute(0xD800u32) };
const _TRANSMUTE_PTR_NULL_OK: *const u8 = unsafe { transmute(0usize) };
const _TRANSMUTE_REF_NULL_BAD: &u8 = unsafe { transmute(0usize) };

#[repr(C)]
union PtrInt {
    r: &'static u32,
    n: usize,
}
const _PTR_TO_INT_BAD: usize = unsafe { PtrInt { r: &42 }.n };

enum Void {}
const _UNINHAB_BAD: Void = unsafe { transmute(()) };

trait Tr {}
const _VTABLE_BAD: &dyn Tr = unsafe { transmute((&92u8, &[0usize, 1, 1000])) };

#[repr(C)]
#[derive(Copy, Clone)]
struct SliceRepr {
    ptr: *const u8,
    len: usize,
}
union SliceU {
    r: SliceRepr,
    s: &'static [u8],
}
const _SLICE_TOO_LONG_BAD: &[u8] = unsafe {
    SliceU { r: SliceRepr { ptr: &42, len: usize::MAX } }.s
};

// --- write through immutable ref, alignment, is_null, enum overwrite ---
const _WRITE_MUT_OK: () = unsafe {
    let mut x = 0;
    let p = &mut x as *mut i32;
    *p = 1;
};
const _WRITE_CELL_OK: () = unsafe {
    let x = UnsafeCell::new(0);
    let p = &x as *const _ as *mut i32;
    *p = 1;
};
const _WRITE_IMMUT_BAD: () = unsafe {
    let mut x = 0;
    let p = &x as *const i32 as *mut i32;
    *p = 1;
};

const _ALIGN_UNALIGNED_OK: u32 = unsafe {
    let a = [0u32; 4];
    a.as_ptr().byte_add(1).read_unaligned()
};
const _ALIGN_BAD: u32 = unsafe {
    let a = [0u32; 4];
    *a.as_ptr().byte_add(1)
};
const _CAST_OOB_BAD: u64 = unsafe {
    let a = [0u32; 1];
    *a.as_ptr().cast::<u64>()
};

const _IS_NULL_OK: () = {
    assert!(ptr::null::<u8>().is_null());
    assert!(!ptr::null::<u8>().wrapping_add(1).is_null());
    let x = 15i32;
    let p = &x as *const i32;
    assert!(!p.is_null());
    assert!(!p.wrapping_byte_add(13).is_null());
};
const _IS_NULL_BAD: () = {
    let x = 15i32;
    let p = &x as *const i32;
    assert!(!p.wrapping_sub(512).is_null());
};

enum Over {
    A(u8),
    B,
}
const _ENUM_OVERWRITE_BAD: u8 = {
    let mut e = Over::A(1);
    let p = if let Over::A(x) = &mut e { x as *mut u8 } else { unreachable!() };
    e = Over::B;
    unsafe { *p }
};

// --- statics, extern statics, static mut in const ---
struct SyncCell(UnsafeCell<u32>);
unsafe impl Sync for SyncCell {}
static CELL_STATIC: SyncCell = SyncCell(UnsafeCell::new(1));
static _MOD_STATIC_BAD: () = unsafe {
    *CELL_STATIC.0.get() = 2;
};

static mut MUT_S: i32 = 1;
const _STATIC_MUT_ADDR_OK: *const i32 = &raw const MUT_S;
const _STATIC_MUT_READ_BAD: i32 = unsafe { MUT_S };

extern "C" {
    static EXT_S: u32;
}
static _EXT_REF_OK: &u32 = unsafe { &EXT_S };
static _EXT_READ_BAD: u32 = unsafe { *&EXT_S };

static _SELF_REF_OK: (i32, &'static i32) = (1, &_SELF_REF_OK.0);
const fn copy_zero(x: &i32) -> MaybeUninit<i32> {
    let mut t = MaybeUninit::<i32>::uninit();
    unsafe { ptr::copy(x, t.as_mut_ptr(), 0); }
    t
}
static _SELF_READ_BAD: (i32, MaybeUninit<i32>) = (1, copy_zero(&_SELF_READ_BAD.0));

// --- too-big array in default type arg (vs type alias) ---
#[allow(dead_code)]
type TooBigAlias = [u8; usize::MAX];
#[allow(dead_code)]
struct TooBigDefault<A = [(); { let _ = [0u8; !0usize]; 1 }]>(A);

// --- const generic argument failure ---
trait ConstTr<const N: u32> {}
const fn fail_const() -> u32 { panic!("boom") }
impl ConstTr<{ fail_const() }> for () {}

// --- range pattern with runtime local (E0080) and static (E0158) ---
const RANGE_K: u8 = 5;
static RANGE_S: u8 = 5;

fn range_ok(v: u8) {
    match v {
        0..=RANGE_K => {}
        _ => {}
    }
}

fn range_bad(v: u8) {
    let local = 5u8;
    match v {
        0..=local => {}
        6..=RANGE_S => {}
        _ => {}
    }
}

fn main() {
    range_ok(1);
    range_bad(1);
}
