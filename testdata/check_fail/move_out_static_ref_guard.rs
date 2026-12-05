//~ E0507
// Moves out of statics, `&x` patterns binding a non-Copy referent by value
// (let, for, parameters), and moves of guard bindings.
struct Foo { s: String }
static BAR: Foo = Foo { s: String::new() };
static N: u8 = 1;
const C: Foo = Foo { s: String::new() };
fn test(_: Foo) {}
fn arg_item(&_x: &String) {}
enum E { A(String), B }
fn main() {
    test(BAR);
    let _a = BAR;
    let x = vec![String::new()];
    for &a in x.iter() { let _ = a; }
    let &moved = &String::new();
    let e = E::A(String::new());
    match e {
        E::A(v) if { drop(v); false } => {}
        _ => {}
    }
    // fine: consts, Copy statics, borrows of statics, ref patterns
    test(C);
    let _n = N;
    let _r = &BAR;
    let _l = BAR.s.len();
    for &n in [1u8].iter() { let _ = n; }
    for &ref s in x.iter() { let _ = s; }
    let f = E::B;
    match f {
        E::A(ref v) if v.is_empty() => {}
        _ => {}
    }
    let _ = moved;
    // fine: a destructuring let of a static binding only Copy fields
    struct P(String, u16);
    static PS: P = P(String::new(), 3);
    let P(_, _k) = PS;
}
