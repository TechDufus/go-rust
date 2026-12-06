//@ edition: 2015
// keyword_idents: identifiers that are keywords of a later edition (`async`,
// `await`, `try`, `dyn` in 2015, `gen` before 2024), also in macro
// definitions and inputs, at the levels attributes give each token. `dyn`
// before a type is the 2015 keyword; raw identifiers and `$name` are fine.
#![deny(keyword_idents)]
#![allow(dead_code, unused_variables, unused_macros, non_camel_case_types)]
trait Tr {}
fn async() {}
fn await() {}
fn dyn() {}
fn gen() {}
fn r#async2() {}
fn f(_: Box<dyn Tr>) {}
fn g(_: &dyn Tr) {}
fn h() -> Result<(), ()> { try!(Ok(())); Ok(()) }
macro_rules! m { ($try:ident) => { let await = 1; let dyn = 2; }; }
macro_rules! n { ($x:ident) => {}; }
fn main() {
    n!(gen);
    n!(async);
    n!(dyn);
    let dyn = 1;
    let _ = dyn + 1;
    #[allow(keyword_idents)]
    let async = 2;
    #[allow(keyword_idents)]
    fn try() {}
    let _ = r#try();
    let gen = 3;
}
