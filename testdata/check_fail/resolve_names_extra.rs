// Tests for E0426, E0767, E0404, E0573, E0423, E0425, E0603, E0432, E0433, E0659
// plus valid look-alikes.
#![allow(dead_code, unused_variables, unused_imports, unused_labels, unreachable_code)]

// ---- E0603: private items, empty braces, std::sys, Self tuple ctor ----
mod empty_priv {
    mod hidden {}
    pub mod visible {}
}
use empty_priv::hidden::{};
use empty_priv::visible::{}; // valid look-alike

// ---- E0432 / E0433 / E0659: imports & derive absolute path ----
mod has_mac {
    macro_rules! m {
        () => {};
    }
}
use crate::has_mac::m;
use alloc::rc::Rc;

mod amb_a {
    mod c {
        pub struct E;
    }
    mod d {
        pub struct E;
    }
    pub use self::c::*;
    pub use self::d::*;
}
use self::amb_a::E::nope;

// ---- E0404: expected trait ----
struct NotATrait;
enum NotATraitEnum {}
fn bad_bound_prim<N: u32>() {}
fn bad_bound_struct() -> impl NotATrait {
    NotATrait
}
fn bad_bound_enum<T: NotATraitEnum>() {}
fn bad_bound_derive(_: impl Debug) {}
fn bad_qself_prim() {
    let _ = <String as str>::len(&String::new());
}
fn ok_bounds(_: impl Clone) {} // valid look-alike

// ---- E0573: expected type ----
mod type_mod {}
enum TypeEnum {
    Var,
}
const TYPE_CONST: u8 = 1;
fn bad_ty_mod(_: type_mod) {}
fn bad_ty_var(_: TypeEnum::Var) {}
fn bad_ty_ok(_: Ok) {}
fn bad_ty_const(_: TYPE_CONST) {}
struct BadConstParam<const C: u8>(C);
fn bad_local_ty(x: x) {}
type BadTool = rustfmt;

// ---- E0423 & E0425: values, attrs, macros, traits, modules ----
mod val_mod {
    pub struct Named {
        pub x: i32,
    }
    pub fn exists() {}
}
fn check_values() {
    let _ = path;
    let _ = assert_eq::<()>();
    let _ = Into;
    let _ = val_mod::Named;
    val_mod::missing();
    val_mod::exists(); // valid look-alike
    let _ = std::sys::io::errno();
    let _ = ::val_mod::exists;
    let _ = std::f64::LOG10_2;
    let _ = std::f64::INFINITY; // valid look-alike
}

// ---- E0426 & E0767: labels & macro hygiene ----
macro_rules! outer_break {
    () => {
        break 'x;
    };
}
fn check_labels() {
    loop {
        break 'undef;
    }
    'x: loop {
        outer_break!();
    }
    'outer: loop {
        let _ = || {
            loop {
                continue 'outer;
            }
        };
        break;
    }
    'outer2: loop {
        fn nested() {
            loop {
                break 'outer2;
            }
        }
        break;
    }
}

fn main() {}
