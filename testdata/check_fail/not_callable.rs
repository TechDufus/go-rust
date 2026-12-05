//~ E0618
struct Unit;
struct Tup(u8);
enum E { A, B(u8) }
const C: u8 = 3;
static ST: i32 = 1;
fn f() -> u8 { 1 }
fn main() {
    let x = 5;
    x();
    Unit();
    E::A();
    C();
    ST();
    let s = String::new();
    s(1);
    let t = Tup(1);
    t();
    let g = f;
    g();
    let c = || 1;
    c();
    let r = &f;
    r();
    "str"();
    let b = Box::new(f);
    b();
}
struct D;
impl std::ops::Deref for D {
    type Target = fn() -> u8;
    fn deref(&self) -> &Self::Target { &(f as fn() -> u8) }
}
fn shadow() {
    let f = 1;
    let _ = f;
    {
        fn f() {}
        f(); // fine: the block item shadows the local
    }
    let d = D;
    let _ = d(); // fine: D derefs to a fn pointer
}
