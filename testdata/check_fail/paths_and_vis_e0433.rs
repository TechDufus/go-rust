#![crate_type = "lib"]
#![allow(unused_imports, dead_code, unused_variables)]

use std::sync::mpsc;

// 1. `use` keyword errors (E0433).
use super::missing;
use clippy::time::Instant;
mod foo {}
use foo::{::bar, super::bar, self::bar};
mod a {
    use ::super::foo;
    use ::crate::foo as f2;
    use super::foo as ok_super; // valid
}

// 2. Non-start `crate`/`super`/`$crate` and `::crate`/`::super` in paths.
mod m {
    pub struct S;
    pub fn f() {
        let _ = ::crate::foo;
        let _ = crate::super::S;
        let _ = crate::m::S; // valid
    }
}

// 3. Visibilities (`pub(super)`, `pub(in ...)`): E0433, E0577, E0742.
pub(super) struct BadSuperRoot;
pub(in crate::nonexistent) struct BadInMissing;
pub enum E {}
pub trait Tr {}
pub(in crate::E) struct BadInEnum;
pub(in crate::Tr) struct BadInTrait;
pub(in crate::m) struct BadInChild;
pub struct WithFields {
    pub(in crate::nonexistent) f: u8,
    pub(in crate) ok: u8, // valid
}
impl WithFields {
    pub(super) fn bad_impl_vis() {}
}
mod parent_ok {
    pub(super) struct OkSuper;
    pub(in crate::parent_ok) struct OkSelf;
    pub(in crate) struct OkCrate;
    pub struct Inner {
        pub(in crate::parent_ok) f: u8,
    }
    impl Inner {
        pub(super) fn ok_impl_vis() {}
    }
}

// 4. Multi-segment trait path with unresolved head (E0433, not E0405).
pub struct T;
impl fmt::Debug for T {}

// 5. Standalone `super` in pattern and expression positions.
pub fn bad_super_uses() {
    let super = 1;
    super();
}

// 6. Value/function used as path prefix (E0433).
pub fn fn_as_prefix() {
    let _ = mpsc::channel::new(1);
    let _ = m::f::bar();
}

// 7. Closed main-crate glob re-export chains (E0433).
mod orig {}
mod re1 {
    pub use super::orig::*;
    pub use super::re2::*;
}
mod re2 {
    pub use super::re1::*;
}
pub fn bad_reexport() {
    re1::missing::foo();
}

// 8. Multi-segment derive / std builtin attribute paths (E0433).
#[derive(Tr::Anything)]
#[core::bench]
#[std::test]
pub struct BadAttrs;
