// `for t in c.take_inner().inner`: the iterated expression (a field of a
// call result) is evaluated exactly once. Evaluating it twice let the second
// `take_inner` see a unique Rc and steal the shared Vec (proc-macro2's
// TokenStream::extend, serde_derive output).
use std::mem::{self, ManuallyDrop};
use std::ptr;
use std::rc::Rc;

struct Builder {
    inner: Vec<String>,
}

#[derive(Clone)]
struct Stream {
    inner: Rc<Vec<String>>,
}

impl Stream {
    fn take_inner(self) -> Builder {
        println!("take_inner");
        let mut nodrop = ManuallyDrop::new(self);
        let mut rc = unsafe { ptr::read(&nodrop.inner) };
        let _ = &mut nodrop;
        let v = if let Some(owned) = Rc::get_mut(&mut rc) {
            mem::take(owned)
        } else {
            Vec::clone(&rc)
        };
        Builder { inner: v }
    }
}

fn pair() -> (Vec<i32>, i32) {
    println!("pair");
    (vec![1, 2, 3], 9)
}

fn main() {
    let s = Stream { inner: Rc::new(vec!["a".to_string(), "b".to_string()]) };
    let mut out = Vec::new();
    for t in s.clone().take_inner().inner {
        out.push(t);
    }
    println!("{:?} {:?} {}", out, s.inner, Rc::strong_count(&s.inner));
    let mut sum = 0;
    for x in pair().0 {
        sum += x;
    }
    for x in &pair().0 {
        sum += x;
    }
    println!("{}", sum);
}
