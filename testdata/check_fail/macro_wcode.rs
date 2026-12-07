// Pinned regression tests for Wave 8 macro-expansion recovery and wrong-code fixes.

// 1. Patterns in macro-expanded trait methods without bodies (E0642),
//    fn pointer types (E0561), and foreign fns (E0130), plus valid plain ident pat.
macro_rules! trait_pat {
    ($pat:pat) => {
        trait Tr {
            fn trait_method($pat: u8);
        }
    };
}
macro_rules! fnptr_pat {
    ($pat:pat) => {
        type FnPtr = fn($pat: u8);
    };
}
macro_rules! foreign_pat {
    ($pat:pat) => {
        extern "C" {
            fn foreign_fn($pat: u8);
        }
    };
}

mod good_pat {
    trait_pat!(ok_a);
    fnptr_pat!(ok_b);
    foreign_pat!(ok_c);
}

mod bad_pat {
    trait_pat!((bad, a));
    fnptr_pat!((bad, b));
    foreign_pat!((bad, c));
}

// 2. Unused type parameter when a struct field uses an expression-only builtin
//    type macro (E0392), alongside a valid type macro that uses T.
macro_rules! id_ty {
    ($t:ty) => {
        $t
    };
}

struct UsedByMacro<T>(id_ty!(T));

struct BadMacroField<T> {
    f: vec![T],
}

// 3. Unbraced macro invocation in const generic argument slot (E0747),
//    alongside valid braced const generic macro argument.
macro_rules! one_const {
    () => {
        1
    };
}

struct ConstHolder<const N: usize>;

fn test_const_generic_macro() {
    let _ok = ConstHolder::<{ one_const!() }>;
    let _bad = ConstHolder::<id_ty!(u32)>;
}

// 4. Feature gate recorded while matching macro fragment before compile_error! (E0658).
macro_rules! gate_then_err {
    ($ty:ty) => {
        compile_error!("ty");
    };
}

gate_then_err! { impl async Marker }

trait Marker {}

// 5. Recovery past item-level compile_error! allows subsequent typecheck (E0308).
fn main() {
    let _recovery: () = 0;
}
