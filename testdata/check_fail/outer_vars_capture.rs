// 1. E0434: nested fn and impl methods cannot capture enclosing locals, params, or `self`.
fn fn_captures_local() {
    let y = 5;
    fn inner() -> i32 {
        y
    }
}

fn impl_captures_param(k: u64) {
    struct S(u64);
    impl S {
        fn reset(&mut self) {
            self.0 = k;
        }
    }
}

struct MethodSelf;
impl MethodSelf {
    fn m(&self) {
        fn inner() {
            let _ = self;
        }
    }
}

fn fn_inside_const_captures() {
    const _Y: i32 = {
        let z = 1;
        fn g() -> i32 {
            z
        }
        0
    };
}

// 2. E0435: runtime locals, params, closure params, and `self` in const contexts.
fn const_and_static_items(p: isize) {
    let x = 5i32;
    const Y: i32 = x;
    static Z: isize = p + 1;
}

fn assoc_const_local() {
    let n: usize = 0;
    struct Foo;
    impl Foo {
        const N: usize = n;
    }
}

struct StaticSelf;
impl StaticSelf {
    fn m(&self) {
        static _X: &StaticSelf = self;
    }
}

fn array_and_repeat(n: usize) {
    let len = 3usize;
    let _: [u8; len];
    let _ = [0; n];
    let _ = [0; len];
    let _ = |k: usize| [0; k];
    type LocalArr = [u8; len];
}

const fn const_block_param(a: usize) -> usize {
    const { a }
}

fn const_block_pat_bindings() {
    if let Some(v) = Some(1) {
        let _ = const { v };
    }
    let Some(w) = Some(2) else { return };
    let _ = const { w };
}

fn fn_inside_const_block() {
    let x = 1;
    let _ = const {
        fn g() -> i32 {
            x
        }
        0
    };
}

fn enum_discriminant_local() {
    let foo: isize = 100;
    enum Stuff {
        Bar = foo,
    }
}

// 3. Valid look-alikes that must stay accepted.
fn ok_cases<const N: usize>(x: usize) {
    // vec![elem; len] takes a runtime length.
    let _ = vec![0u8; x];
    // Const generic parameters are allowed in arrays and const blocks.
    let _ = [0u8; N];
    let _ = const { N };
    // Locals declared inside a const block are allowed.
    let _ = const {
        let a = 1;
        a + 1
    };
    // Inner block-local const shadows an enclosing parameter or local.
    let shadow = 1usize;
    {
        const shadow: usize = 2;
        fn use_shadow() -> usize {
            shadow
        }
        let _ = [0; shadow];
        let _ = use_shadow();
    }
    // Nested fn can call sibling fn and use local consts.
    const K: i32 = 7;
    fn helper() -> i32 {
        K
    }
    fn caller() -> i32 {
        helper()
    }
    let _ = caller();
}

const fn ok_const_fn(x: usize) -> usize {
    x + 1
}

fn main() {}
