// Tests for E0451 (private fields in struct/union literals, FRU, patterns, restricted vis, Box)
// and E0603 (`Self(...)` private tuple struct constructor), plus valid look-alikes.
#![allow(dead_code, unused_variables, unused_imports, unused_labels, unreachable_code)]

mod priv_mod {
    pub struct Foo {
        pub a: i32,
        b: i32,
    }
    pub struct Tup(pub u8, pub(self) u8);
    pub struct PubTup(pub u8);
    pub union U {
        pub a: u8,
        pub(super) b: u8,
        c: u8,
    }
    pub mod sub {
        pub struct Restricted {
            pub(in crate::priv_mod) x: i32,
        }
    }
    pub fn make_foo() -> Foo {
        Foo { a: 1, b: 2 }
    }
    pub fn make_tup() -> Tup {
        Tup(1, 2)
    }
    pub fn make_u() -> U {
        U { a: 0 }
    }
    fn ok_inside_parent() {
        let _ = sub::Restricted { x: 0 };
    }
    impl Foo {
        const SECRET: i32 = 1;
        pub const PUBLIC: i32 = 2;
        fn hidden_fn() -> Foo {
            Foo { a: 0, b: 0 }
        }
        fn hidden_method(&self) {}
        pub fn public_method(&self) {}
        fn shadowed_by_trait(&self) -> u32 {
            0
        }
    }
    pub trait VisTrait {
        fn shadowed_by_trait(&self) -> bool {
            true
        }
    }
    impl VisTrait for Foo {}
}

// Valid look-alike: inherent impl inside a free fn in crate root is visible in main().
fn define_local_impl() {
    impl priv_mod::Foo {
        fn crate_root_method(&self) {}
    }
}

// Valid look-alike: enum variant fields have no field privacy.
mod enum_mod {
    pub enum Shape {
        Named { x: i32 },
    }
}

// Valid look-alike: disjoint concrete inherent impls.
struct Disjoint<T>(T);
impl Disjoint<i32> {
    fn ok(&self) {}
}
impl Disjoint<u32> {
    fn ok(&self) {}
}

// Valid look-alikes for labels and const-param defaults.
struct N;
struct DefaultConstName<const N: usize = 1, T = N>(T);

fn valid_labels() {
    'a: loop {
        macro_rules! inner_break {
            () => {
                break 'a;
            };
        }
        inner_break!();
    }
    loop {
        'w: while break 'w {}
    }
    let _: i32 = 'blk: {
        break 'blk 1;
    };
}

fn check_privacy() {
    use priv_mod::VisTrait;

    // E0451: struct literal, FRU, struct pattern, tuple struct pattern, union, restricted vis, Box.
    let f = priv_mod::Foo { a: 0, b: 0 };
    let _ = priv_mod::Foo { a: 1, ..priv_mod::make_foo() };
    let priv_mod::Foo { a, b } = f;
    let priv_mod::Tup { 1: _, .. } = priv_mod::make_tup();
    let _ = priv_mod::U { c: 0 };
    unsafe {
        let priv_mod::U { a } = priv_mod::make_u();
        let priv_mod::U { b } = priv_mod::make_u();
        let priv_mod::U { c } = priv_mod::make_u();
        let _ = (a, b, c);
    }
    let _ = priv_mod::sub::Restricted { x: 1 };
    let Box { 0: _, .. }: Box<()>;

    // Valid look-alikes (must stay accepted):
    let Box { .. }: Box<()>;
    let _ = priv_mod::PubTup(1);
    let _ = priv_mod::U { a: 1 };
    let _ = priv_mod::U { b: 2 };
    let _ = enum_mod::Shape::Named { x: 42 };
    let _ = std::num::Wrapping(1u8);
    let _ = (a, b);

    // Valid look-alikes for methods:
    let ok_f = priv_mod::make_foo();
    let _ = priv_mod::Foo::PUBLIC;
    ok_f.public_method();
    ok_f.crate_root_method();
    let _: bool = ok_f.shadowed_by_trait();
}

fn main() {}
