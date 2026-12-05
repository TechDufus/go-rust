//~ E0308 E0317
struct S;
fn returns_i32() -> i32 { 1 }
fn foo() {}
fn unit_tail() {
    returns_i32()
}
fn res_tail() {
    Ok::<S, ()>(S)
}
fn bool_tail(x: Option<u8>) -> bool {
    if x.is_some() {
        return true;
    }
}
fn main() {
    let x: () = 42;
    let _: () = foo;
    let b = Box::new('c');
    match b {
        'c' => (),
        _ => (),
    }
    let (a, c);
    (a, a, c) = (1, 2);
    let s = "hello";
    let u: &str = if true { &s[..2] } else { s };
    let t: (i32, i32) = (1, 2, 3);
    let v: [u8; 2] = [1, 2, 3];
    let _ = x;
    let _ = u;
}
