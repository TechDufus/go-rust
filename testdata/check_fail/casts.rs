struct S { a: u8 }
#[derive(Clone, Copy)]
enum E { A, B }
enum F { X(u8) }
fn f() {}
fn main() {
    let s = S { a: 1 };
    let e = E::A;
    let x = 5u32;
    let r = &x;
    let st = String::new();
    let _ = s as u32;
    let _ = e as u32;
    let _ = e as f32;
    let _ = F::X(1) as u8;
    let _ = r as usize;
    let _ = true as f32;
    let _ = 'c' as f64;
    let _ = x as char;
    let _ = 65u8 as char;
    let _ = 66 as char;
    let _ = 1.5f32 as char;
    let _ = x as bool;
    let _ = st as u8;
    let _ = 5 as String;
    let _ = r as *const u32;
    let _ = f as usize;
    let _ = f as f64;
    let _ = (1, 2) as u8;
    let _ = 3.0 as u8;
    let _ = 'a' as u8;
    let _ = true as i32;
    let _ = s.a as i64;
}

// Fine: an annotated raw pointer with an associated-type pointee is a raw
// pointer even where the pointee stays unresolved, so it casts to usize.
fn addr<T: std::ops::Deref>(t: &T) -> usize
where
    T::Target: Sized,
{
    let p: *const T::Target = &**t;
    p as usize
}
