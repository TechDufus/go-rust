//~ E0609 E0610 E0615
struct S { x: u32 }
impl S { fn method(&self) {} }
enum E { A, B(u8) }
struct T(u8, u16);
fn main() {
    let s = S { x: 0 };
    let _ = s.y;
    s.method;
    let e = E::A;
    let _ = e.a;
    let _ = E::B(1).0;
    let t = T(1, 2);
    let _ = t.2;
    let n = 5u8;
    let _ = n.foo;
    let _ = true.x;
    let r = &s;
    let _ = r.z;
}
