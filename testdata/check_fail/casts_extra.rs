// Extended `as` casts (E0605, E0606): unit/never casts, casts to references
// and fn pointers, capturing closures to fn pointers, fn item ABI/arity
// mismatches, non-unit-only enums, float/c-enum/pointer casts, integer to wide
// pointer casts, and invalid `&T as *const/*mut U` casts, plus valid look-alikes.
#![allow(dead_code, unused_variables)]

enum UnitOnly {
    A = 0,
}

#[repr(u8)]
enum EmptyTupleEnum {
    Foo() = 1,
    Bar {} = 2,
    Baz = 3,
}

struct Unsized([u8]);

fn takes_one(_x: isize) {}
fn takes_none() {}

fn generic_ref_cast<T>(x: T) {
    let _ = x as &i32;
}

fn main() {
    // E0605: unit and never casts
    let _ = () as u32;
    let _ = 0u32 as ();
    let _ = 22i32 as !;
    let _ = () as ();

    // E0605: casts to references
    let p: *const i32 = &0;
    let _ = 0 as &dyn std::any::Any;
    let _ = p as &i32;

    // E0605: casts to fn pointers
    let _ = 5u64 as fn(isize) -> isize;
    let _ = takes_one as extern "C" fn() -> isize;
    let _ = takes_none as fn();
    let captured = 1u8;
    let _ = (|| captured) as fn() -> u8;
    let _ = (|| 1u8) as fn() -> u8;

    // E0605: non-unit-only enum to integer
    let _ = EmptyTupleEnum::Foo() as u8;

    // E0606: float <-> pointer, unit-only enum -> pointer
    let _ = 1.0 as *const u8;
    let _ = p as f32;
    let _ = UnitOnly::A as *const isize;

    // E0606: integer -> wide pointer
    let _ = 0usize as *const [u8];
    let _ = 0usize as *const str;
    let _ = 0usize as *const dyn std::fmt::Debug;
    let _ = 0usize as *const u8;

    // E0606: `&T as *mut U` and mismatched `&T as *const U`
    let arr: [u8; 3] = [1, 2, 3];
    let _ = &arr as *mut u8;
    let _: *mut u8 = &arr as *mut _;
    let _ = &arr as *const [u32; 3];
    let _ = &arr as *const i8;
    let s: &str = "hi";
    let _ = s as *const u8;
    let _ = &s as *const u8;
    let _ = &[] as *const Unsized;

    // Valid look-alikes
    let _ = &arr as *const u8;
    let _ = &arr as *const [u8];
    let _ = &arr as *const [u8; 3];
    let mut marr = [1u8, 2, 3];
    let _ = &mut marr as *mut u8;
    let _ = &mut marr as *const u8;
    let _ = s as *const str;
    let _ = &s as *const &str;
    let owned = String::new();
    let _ = &owned as *const String;
    let v = vec![1u8];
    let _ = &v as *const Vec<u8>;
    let b = Box::new(1u8);
    let _ = &b as *const Box<u8>;
    let _ = p as *mut i32;
    let _ = p as *const u8;
    let _ = UnitOnly::A as usize;
}
