#![allow(dead_code, unused_imports, unused_macros, unused_variables)]

// 1. `guard` macro fragment specifier (E0658)
macro_rules! m_guard {
    ($x:guard) => {};
}

// 3. `?` in const fn / const block (E0658)
const fn const_try() -> Option<()> {
    Some(())?;
    None
}
fn non_const_try() -> Option<()> {
    Some(())?; // valid outside const
    None
}

// 4. `const` C-variadic function (E0658)
const unsafe extern "C" fn const_var(x: i32, ap: ...) {
    core::mem::forget(ap);
}

// 5. `use` associated items of traits (E0658)
trait MyTr {
    const C: u8 = 1;
    fn f();
}
use MyTr::C;
use MyTr::f;
use MyTr::*;
mod ok_self_import {
    use super::MyTr::{self}; // valid: imports the trait itself
}

// 6. Qualified paths in struct literals, struct patterns, and tuple struct patterns (E0658)
struct S {
    br: i8,
}
trait HasAssoc {
    type Assoc;
}
impl HasAssoc for () {
    type Assoc = S;
}
enum E {
    V(u8),
}
fn more_qualified() {
    let <() as HasAssoc>::Assoc { br } = S { br: 1 };
    let _ = <() as HasAssoc>::Assoc { br: 2 };
    let <E>::V(..) = E::V(0);
    let S { br: _ } = S { br: 3 }; // valid
}

// 7. Gated attributes inside expanded macro items (E0658)
macro_rules! gen_gated {
    () => {
        #[allow_internal_unsafe]
        macro_rules! inner_m {
            () => {};
        }
    };
}
gen_gated!();

// 8. `#[track_caller]` on closure argument (E0658)
fn takes_closure<F: Fn(u8) -> u8>(_: F) {}
fn closure_attr() {
    takes_closure(#[track_caller] |x| x);
    takes_closure(#[allow(unused)] |x| x); // valid
}

// 9. `offset_of!` on enum (E0658)
fn offset_enum() {
    let _ = std::mem::offset_of!(E, V.0);
}

// 10. Pre-cfg associated const equality & async bound in dropped macro item (E0658)
#[cfg(false)]
fn cfg_off_assoc_const() {
    bar::<Item = 42>();
}

macro_rules! drop_item {
    ($x:item) => {};
}
drop_item! {
    async fn dropped() -> impl async Fn() {}
}

fn main() {}
