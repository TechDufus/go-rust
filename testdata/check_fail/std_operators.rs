//~ E0369
// Operators std does not implement for the left operand's type: arithmetic on
// Vec, Box, (), Option, String (but +), &str, &&{integer}, bool, char; ==
// on fn items and on containers of types without PartialEq.
struct X;
fn f() {}
fn g() {}
fn main() {
    let i = vec![1];
    let j = vec![2];
    let _ = i + j;
    let b: Box<isize> = Box::new(1);
    let _ = b + 1;
    let _ = () + ();
    let _ = "a".to_string() ^ "b".to_string();
    let s = "a";
    let _ = s + ", w";
    let x = &&3;
    let _ = x % 2 == 0;
    let _ = true * false;
    let _ = 'a' + 'b';
    let _ = f == f;
    let xs = [X, X];
    let _ = xs == [X, X];
    let v = vec![X];
    let _ = v == vec![X];
    let o = Some(1);
    let _ = o + 1;
    // fine
    let _ = &1 + 2;
    let _ = String::new() + "x";
    let _ = true & false;
    let _ = [1, 2] == [1, 2];
    let _ = vec![1] == [1];
    let _ = (1, 2) == (1, 2);
    let _ = f as fn() == g as fn();
    let _ = std::time::Duration::from_secs(1) + std::time::Duration::from_secs(2);
    let _ = std::num::Wrapping(1u8) + std::num::Wrapping(2);
}
