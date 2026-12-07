// Additional attribute & macro matcher hard errors, with valid look-alikes.
#![allow(dead_code, unused_variables, unused_macros)]

#[deprecated = "a"]
#[deprecated = "b"]
fn dup_deprecated() {}

#[debugger_visualizer(natvis_file = "x.natvis")]
fn bad_debugger_vis() {}

#[link_ordinal(1)]
struct BadLinkOrd;

#[link(name = "foo")]
extern "C" {
    #[link_name = "a"]
    #[link_ordinal(2)]
    fn ord_and_name();
}

#[ignore(some_lint)]
fn bad_ignore() {}

#[doc(alias = "SameAlias")]
struct SameAlias;

// Valid attribute look-alikes (must stay accepted):
#[deprecated = "only once"]
fn ok_deprecated() {}

#[no_mangle]
pub fn ok_lifetime_no_mangle<'a>(x: &'a i32) -> &'a i32 {
    x
}

#[ignore = "valid reason"]
fn ok_ignore() {}

#[macro_use]
mod ok_macro_use {}

#[doc(alias = "DifferentAlias")]
struct OkDocAlias;

fn main() {}
