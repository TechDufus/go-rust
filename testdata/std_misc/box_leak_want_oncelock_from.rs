// `Box::leak(Box::new(OnceLock::new()))` wanted as `&'static OnceLock<usize>`:
// the wanted pointee types the boxed value. OnceLock's From / Clone /
// PartialEq impls.
use std::sync::OnceLock;

fn main() {
    let shared: &'static OnceLock<usize> = Box::leak(Box::new(OnceLock::new()));
    println!("{}", shared.get_or_init(|| 1000));
    let raw: *mut Vec<u16> = Box::into_raw(Box::new(Vec::new()));
    unsafe {
        (*raw).push(7);
        println!("{:?}", *raw);
        drop(Box::from_raw(raw));
    }
    let from: OnceLock<u32> = OnceLock::from(5);
    let c = from.clone();
    println!("{:?} {:?} {}", from.get(), c.get(), from == c);
    let empty: OnceLock<u32> = OnceLock::new();
    println!("{} {:?}", empty == OnceLock::new(), empty.clone().get());
}
