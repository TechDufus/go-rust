// The value of a built-in key-value attribute must be a literal; a macro
// call is expanded (except in crate attributes rustc reads before expansion,
// such as `#![recursion_limit = foo!()]`, where rustc stops at once).
trait MyTrait {
    #[doc = MyTrait]
    fn myfun();
}
#[diagnostic::on_unimplemented = 1 + 1]
trait A {}
// fine
#[doc = concat!("a", "b")]
#[deprecated = "x"]
fn ok() {}
#[must_use = concat!("a")]
fn m() -> u8 { 0 }
macro_rules! d { ($e:expr) => { #[doc = $e] fn dd() {} } }
d!("x");
#[cfg(false)]
#[doc = 1 + 2]
fn skipped() {}
fn main() { ok(); }
