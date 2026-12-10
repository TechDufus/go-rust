// deny(deprecated) on deprecated std methods: str trim_left/right(_matches),
// slice connect, integer-atomic compare_and_swap, dyn Error description/cause,
// also through the `str::` path. Look-alikes: an #[allow(deprecated)] fn, a
// user type's own `connect`, a user module named `str`.
#![deny(deprecated)]
use std::sync::atomic::{AtomicUsize, Ordering};

mod str_like {
    pub fn trim_left(s: &str) -> &str {
        s
    }
}

struct Net;
impl Net {
    fn connect(&self, _to: &str) -> bool {
        true
    }
}

#[allow(deprecated)]
fn allowed() {
    let _ = "  a".trim_left();
}

fn main() {
    let s = String::from("  x  ");
    let _ = s.trim_left();
    let _ = s.trim_right();
    let _ = "xxa".trim_left_matches('x');
    let _ = "axx".trim_right_matches('x');
    let _ = str::trim_right("  y");
    let v = vec!["a", "b"];
    let _ = v.connect(",");
    let _ = [["a"], ["b"]].connect(&",");
    let a = AtomicUsize::new(0);
    let _ = a.compare_and_swap(0, 1, Ordering::SeqCst);
    let e: Box<dyn std::error::Error> = "e".into();
    let _ = e.description();
    let _ = e.cause();
    let _ = s.trim_start();
    let _ = v.join(",");
    let _ = Net.connect("h");
    let _ = str_like::trim_left(" z");
    allowed();
}
