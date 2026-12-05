//~ E0133
// Union fields read outside unsafe code. rustc reports E0133 only for
// bodies that type-check, so the field-type errors are in their own file.
#[derive(Clone, Copy)]
union U { a: u32, b: f32 }
union W { n: std::mem::ManuallyDrop<String>, m: u8 }
fn param(U { a }: U) -> u32 { a }
fn main() {
    let mut u = U { a: 1 };
    let _ = u.a;
    u.a += 1;
    let _r = &u.b;
    match u { U { a } => { let _ = a; } }
    let U { b: _x } = u;
    let mut w = W { m: 1 };
    let _ = &mut w.m;
    // fine: writes, raw borrows, wildcard patterns, unsafe blocks
    u.a = 2;
    w.m = 3;
    let _p = &raw const u.a;
    let _ = std::ptr::addr_of!(u.b);
    let U { b: _ } = u;
    match u { U { a: _ | _ } => {} }
    unsafe { let _ = u.b; }
    let _ = param(u);
}
