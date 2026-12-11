// A generic `F: FnOnce() -> T` / `FnMut(u8) -> T` given a boxed trait object
// (`Box<dyn FnOnce() -> u8>`): T is the trait object's return type.
fn call_now<F: FnOnce() -> T, T>(f: F) -> T {
    f()
}

fn call_mut<F: FnMut(u8) -> T, T>(mut f: F) -> T {
    f(2)
}

fn main() {
    let k: Box<dyn FnOnce() -> u8> = Box::new(|| 5);
    println!("{}", call_now(k));
    let s: Box<dyn Fn() -> String> = Box::new(|| String::from("s"));
    println!("{}", call_now(s));
    let m: Box<dyn FnMut(u8) -> u32> = Box::new(|x| x as u32 * 10);
    println!("{}", call_mut(m));
}
