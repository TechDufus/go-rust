// unknown_lints (here denied through `warnings`): lint names rustc does
// not know, at the name, on the crate, items and inline modules (whose own
// lint levels apply); a scoped lint of an unknown tool is E0710 whatever the
// level.
#![deny(warnings)]
#![allow(nonex_lint_top_level)]
#[allow(nonex_lint_fn, dead_code)]
fn f() {}
mod m {
    #![allow(nonex_lint_mod_inner)]
}
#[warn(foo::bar)]
fn g() {}
#[allow(unknown_lints)]
mod allowed {
    #[allow(nonex_lint_fn)]
    pub fn h() {}
}
// fine
#[allow(clippy::all, rustdoc::broken_intra_doc_links, unused, reason = "x")]
fn main() {
    g();
    allowed::h();
}
