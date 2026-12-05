//~ E0005
enum Void {}
fn void() { let a: Option<Void> = None; let None = a; }
enum E { A(u8), B }
struct S(u8, bool);
fn f(Some(x): Option<u8>) {}
fn main() {
    let o = Some(1u8);
    let Some(a) = o;
    let Some(b) = o else { return };
    let (c, true) = (1u8, false);
    let S(d, _) = S(1, true);
    let E::A(e) = E::B;
    let [g, ..] = [1u8, 2];
    let &h = &3u8;
    for Some(i) in vec![Some(1u8)] {}
    let _ = (a, b, c, d, e, g, h);
}
