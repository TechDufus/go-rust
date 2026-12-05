//~ E0277
// `?` on the wrong carrier for the function, `{}` on types without
// Display (also through a Display bound), and `for` over an unsized slice.
use std::fmt::Display;
use std::path::Path;
fn foo<T: Display>(_: T) {}
fn opt_in_res(a: Option<u8>) -> Result<u8, ()> { let x = a?; Ok(x) }
fn res_in_opt(a: Result<u8, ()>) -> Option<u8> { let x = a?; Some(x) }
fn in_unit(a: Option<u8>) { let _ = a?; }
fn main() {
    let path = Path::new("x");
    let v = vec![1];
    println!("{}", v);
    println!("{}", Some(1));
    foo(());
    for _ in v[1..] {}
    // fine
    println!("{:?} {} {}", v, path.display(), 3);
    foo("s");
    for _ in &v[1..] {}
}
fn fine(a: Option<u8>, r: Result<u8, String>) -> Result<u8, Box<dyn std::error::Error>> {
    let _ = a.ok_or("none")?;
    Ok(r?)
}
