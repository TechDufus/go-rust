//~ noncode:7
#![deny(unused_variables)]
struct P { x: i32, y: i32 }
fn f(a: i32, _b: i32, used: i32) -> i32 { used }
fn main() {
    let x = 1;
    let (a, b) = (1, 2);
    println!("{a}");
    #[allow(unused_variables)]
    let z = 3;
    let P { x: px, y } = P { x: 1, y: 2 };
    let _ = px;
    for i in 0..2 {}
    let c = |q: i32| 1;
    let _ = c;
    match Some(1) { Some(v) => {}, None => {} }
    let _ = f(1, 2, 3);
}
