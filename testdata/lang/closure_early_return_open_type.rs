// A closure whose first `return Ready(None)` leaves T open and a later
// `return Ready(Some(out))` fixes it (tokio's current_thread block_on), with
// the call's result only matched, never annotated.
use std::task::Poll::{self, Pending, Ready};

fn drive<T>(mut f: impl FnMut(u32) -> Poll<T>) -> T {
    let mut i = 0;
    loop {
        if let Ready(v) = f(i) {
            return v;
        }
        i += 1;
    }
}

fn get<F: FnMut() -> R, R>(mut make: F, stop: u32) -> Option<R> {
    loop {
        if let Some(out) = drive(|i| {
            if i == stop {
                return Ready(None);
            }
            if i == 2 {
                return Ready(Some(make()));
            }
            Pending
        }) {
            return Some(out);
        }
        return None;
    }
}

fn main() {
    println!("{:?}", get(|| "made".to_string(), 5));
    println!("{:?}", get(|| (), 1));
    let r: Option<u8> = drive(|i| if i > 3 { Ready(None) } else if i == 1 { Ready(Some(9)) } else { Pending });
    println!("{:?}", r);
}
