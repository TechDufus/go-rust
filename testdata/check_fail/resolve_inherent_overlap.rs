// Tests for E0592 (duplicate definitions in overlapping inherent impls)
// and E0624 (private inherent assoc const, assoc fn, method),
// plus valid disjoint inherent impl and visible trait-shadow look-alikes.
#![allow(dead_code, unused_variables)]

mod priv_methods {
    pub struct S;
    impl S {
        const SECRET: i32 = 1;
        pub const PUBLIC: i32 = 2;
        fn hidden_fn() -> S {
            S
        }
        fn hidden_method(&self) {}
        pub fn public_method(&self) {}
        fn shadowed(&self) -> u32 {
            0
        }
    }
    pub trait VisTr {
        fn shadowed(&self) -> bool {
            true
        }
    }
    impl VisTr for S {}
    pub fn make() -> S {
        S
    }
    pub struct PrivTup(u32);
}

impl priv_methods::PrivTup {
    fn bypass(&self) {
        let Self(x) = self;
        let _ = x;
    }
}

fn check_private_methods() {
    use priv_methods::VisTr;
    let _ = priv_methods::S::SECRET;
    let _ = priv_methods::S::hidden_fn();
    let s = priv_methods::make();
    s.hidden_method();
    // Valid look-alikes:
    let _ = priv_methods::S::PUBLIC;
    s.public_method();
    let _: bool = s.shadowed();
}

struct Dup;
impl Dup {
    fn id() {}
}
impl Dup {
    fn id() {}
}

struct Wrap<T>(T);
impl<T> Wrap<T> {
    fn bar(&self) {}
}
impl Wrap<u32> {
    fn bar(&self) {}
}

// Valid look-alike: disjoint concrete inherent impls.
struct Disjoint<T>(T);
impl Disjoint<i32> {
    fn ok(&self) {}
}
impl Disjoint<u32> {
    fn ok(&self) {}
}

trait DynTr {}
impl dyn DynTr + Send {
    fn dyn_m(&self) {}
}
impl dyn DynTr + Send + Send {
    fn dyn_m(&self) {}
}

fn main() {}
