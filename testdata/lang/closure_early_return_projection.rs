// `return Ready(None)` before `return Ready(Some(m.make()))` whose payload
// is a projection (`M::Out`, tokio's `F::Output`): the placeholder from the
// bare None is refined by the later return, also to `()`.
use std::task::Poll::{self, Pending, Ready};

trait Make {
    type Out;
    fn make(&mut self) -> Self::Out;
}

struct S(u8);
impl Make for S {
    type Out = String;
    fn make(&mut self) -> String {
        format!("s{}", self.0)
    }
}

struct U;
impl Make for U {
    type Out = ();
    fn make(&mut self) {}
}

fn drive<T>(mut f: impl FnMut(u32) -> Poll<T>) -> T {
    let mut i = 0;
    loop {
        if let Ready(v) = f(i) {
            return v;
        }
        i += 1;
    }
}

fn get<M: Make>(mut m: M, stop: u32) -> M::Out {
    loop {
        if let Some(out) = drive(|i| {
            if i == stop {
                return Ready(None);
            }
            if i == 2 {
                return Ready(Some(m.make()));
            }
            Pending
        }) {
            return out;
        }
    }
}

fn main() {
    println!("{:?}", get(S(4), 5));
    println!("{:?}", get(U, 7));
}
