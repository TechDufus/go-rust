// `x.fmt(f)` inside an impl of a std fmt trait calls that trait (in scope
// there): `"Full(..)".fmt(f)` in a Debug impl quotes, `self.0.fmt(f)` in a
// LowerHex impl prints hex. The delegate honours the Formatter's fill, align,
// sign, #, 0, width and precision.
use std::fmt;

struct A;
impl fmt::Debug for A {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        "in-debug".fmt(f)
    }
}
struct B;
impl fmt::Display for B {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        "in-display".fmt(f)
    }
}
struct H(u32);
impl fmt::LowerHex for H {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.fmt(f)
    }
}
mod inner {
    use std::fmt;
    pub struct C;
    impl fmt::Debug for C {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            fn helper(f: &mut fmt::Formatter<'_>) -> fmt::Result {
                5u8.fmt(f)
            }
            helper(f)?;
            'c'.fmt(f)
        }
    }
}

struct D(u32);
impl fmt::Display for D {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.fmt(f)
    }
}
struct S(&'static str);
impl fmt::Display for S {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        self.0.fmt(f)
    }
}

fn main() {
    println!("{:?} {} {:?} {}", A, B, inner::C, format!("{:?}", Some(A)));
    println!("{:x} {:#x} {:08x}", H(255), H(255), H(4096));
    println!("[{:>6}] [{:06}] [{:<4}] [{:+}]", D(42), D(42), D(7), D(3));
    println!("[{:>6}] [{:.2}] [{:-^7}]", S("ab"), S("abcd"), S("x"));
}
