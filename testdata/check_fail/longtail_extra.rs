// Long-tail static checks: attributes, reprs, enums, foreign items, patterns,
// structs/tuples, ranges, labels, generics, impls, traits, unions, and calls,
// paired with valid look-alikes that must not be rejected.

#![forbid(non_snake_case)]

#[allow(non_snake_case)] // E0453: overruled by forbid
fn forbid_violation() {}

#[allow(dead_code)] // ok: different lint
#[deny(non_snake_case)] // ok: deny inside forbid is allowed
fn forbid_ok() {}

#[repr(i32)] // E0084: zero-variant enum repr
enum EmptyWithRepr {}

#[repr(transparent)] // ok: single-variant transparent enum
enum TransOk {
    Only(u8),
}

#[repr(transparent)]
enum TransTwo { // E0731: transparent enum needs 1 variant
    A(u8),
    B(u8),
}

#[repr(transparent, C)] // E0692: transparent cannot combine with C
struct TransPlusC(u8);

#[repr(C, u8)] // E0566: conflicting repr hints on C-like enum
enum ClikeConflict {
    X,
    Y,
}

#[repr(C, u8)] // ok: C + u8 allowed on field-bearing enum
enum FieldBearOk {
    X(u32),
    Y,
}

enum BadDisc { // E0732: explicit discriminant + non-unit variant without repr(int)
    Unit = 1,
    Tup(u8),
}

#[repr(u8)] // ok: repr(u8) allows explicit discriminant on non-unit enum
enum GoodDisc {
    Unit = 1,
    Tup(u8),
}

#[repr(u8)]
enum OverflowDisc {
    A = u8::MAX,
    B, // E0370: discriminant overflow
}

#[track_caller] // E0737: track_caller requires Rust ABI
extern "C" fn track_c() {}

#[track_caller] // ok: Rust ABI
extern "Rust" fn track_rust() {}

extern "C" {
    fn foreign_gen<T>(x: T); // E0044: foreign item with type param
    fn foreign_lt<'a>(x: &'a u8); // ok: lifetime param allowed
    fn foreign_ok(x: u8, _: u16); // ok: simple ident and wild
}

extern "Rust" {
    fn bad_variadic(x: u8, ...); // E0045: variadic requires C-compatible ABI
}

struct MyStruct;
struct MyStruct2;

unsafe impl MyStruct {} // E0197: inherent impl cannot be unsafe

unsafe trait UnsafeTr {}
trait SafeTr {}

impl UnsafeTr for MyStruct {} // E0200: requires unsafe impl
unsafe impl SafeTr for MyStruct {} // E0199: trait is not unsafe
unsafe impl UnsafeTr for MyStruct2 {} // ok

#[derive(Copy, Clone)]
struct CopyAndDrop; // E0184: Copy + Drop mutually exclusive

impl Drop for CopyAndDrop {
    fn drop(&mut self) {}
}

struct GenDrop<T>(T);

impl Drop for GenDrop<i32> { // E0366: specialized Drop impl
    fn drop(&mut self) {}
}

trait Base {}
trait Sub: Base {}

impl Base for dyn Sub {} // E0371: dyn Sub already implements Base

trait Other {}
impl Other for dyn Sub {} // ok: Other is not a supertrait of Sub

impl *mut MyStruct {} // E0390: inherent impl for raw pointer

struct Point {
    x: i32,
    y: i32,
}

struct Pair(i32, i32);

enum Color {
    Named { r: u8, g: u8 },
}

union BadUnion {
    s: String, // E0740: non-Copy without ManuallyDrop
}

union GoodUnion<'a> {
    a: u8,
    b: &'a mut i32, // ok: &mut T allowed in union
    c: (std::mem::ManuallyDrop<String>, i32), // ok: ManuallyDrop tuple
}

fn check_patterns_and_labels() {
    let p = Point {
        x: 1,
        x: 2, // E0062: duplicate field in struct literal
        y: 3,
    };
    let Point { x: _ } = p; // E0027: missing field y

    let Pair { a: _, b: _ } = Pair(1, 2); // E0769: tuple struct written as struct pat
    let Pair { 0: _, .. } = Pair(1, 2); // ok: indexed tuple struct pat with ..

    let c = Color::Named { r: 1, g: 2 };
    let _ = Color::Named { r: 3, ..c }; // E0436: FRU on enum variant

    let r = &[1, 2, 3];
    match r {
        &[x, y] => { let _ = (x, y); } // E0527: array len 3 vs pat len 2
        &[x, y, z, w, ..] => { let _ = (x, y, z, w); } // E0528: pat needs >= 4
        &[_, _, _] => {} // ok
    }

    'blk: {
        break; // E0695: unlabeled break inside labeled block
    }
    'blk2: {
        continue 'blk2; // E0696: continue pointing to labeled block
    }
    'blk3: {
        break 'blk3; // ok: labeled break
    }
    for _ in 0..3 {
        break 1; // E0571: break with value from for loop
    }

    let _: u32 = -1; // E0600: unary `-` on unsigned
    let _ = -1i32 as usize; // ok: signed literal then cast
}

fn check_ranges() {
    match 5u32 {
        10..=5 => {} // E0030: lo > hi
        4..4 => {} // E0579: lo >= hi
        0..=10 => {} // ok
        _ => {}
    }
}

fn check_never() -> ! {
    return; // E0069: bare return in diverging fn
}

type BadFnPtr = for<'a> fn() -> &'a u32; // E0581: unconstrained return lifetime
type GoodFnPtr = for<'a> fn(&'a u32) -> &'a u32; // ok

fn main() {
    let _ = (TransOk::Only(1), FieldBearOk::Y, GoodDisc::Unit);
    let _ = (GoodUnion { a: 0 }, check_patterns_and_labels, check_ranges);
    let _: Option<(BadFnPtr, GoodFnPtr)> = None;
    let _ = check_never;
}
