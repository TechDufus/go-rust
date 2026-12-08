use quote::format_ident;
fn main() {
    let a = "hello";
    let b = "world";
    let id = format_ident!("{}_{}", a, b);
    println!("id = {}", id);
}
