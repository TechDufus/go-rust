// Only a block's tail expression takes the block's expected type;
// earlier expression statements are typed on their own.
fn make<T: Default>() -> T {
    T::default()
}
fn f() -> u8 {
    let s: String = { make::<u8>(); make() };
    print!("[{}] ", s);
    make::<String>();
    println!("{}", 1);
    7
}
fn main() {
    let v: Vec<u8> = {
        Vec::<u32>::new();
        Vec::new()
    };
    println!("{} {}", f(), v.len());
}
