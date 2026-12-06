// E0599: a path naming an associated item of Vec, String, Option or Result
// that std does not have (by the names rustdoc lists), no variant has and
// no trait impl of the user crate provides, reported at the name.
#![allow(unused)]
use std::iter::FromIterator;
trait Mine { fn mine() -> Self; const K: u8; }
impl Mine for Vec<u8> { fn mine() -> Self { Vec::new() } const K: u8 = 1; }
fn hello<Q>() -> Vec<Q> { Vec::<Q>::mew() }
fn a() { let _ = String::frm("x"); }
fn b() { let _ = Option::<u8>::Nothing; }
fn c() { let _: Result<u8, ()> = Result::Okk(1); }
// fine
fn d(v: Vec<u8>) {
    let _ = Vec::<u8>::new(); let _ = Vec::<u8>::with_capacity(1); let _ = String::from("x");
    let _ = Option::<u8>::None; let _ = Option::Some(1); let _ = Vec::<u8>::default();
    let _ = Vec::<u8>::from_iter(0..3u8); let _ = Vec::<u8>::len(&v); let _ = Vec::<u8>::mine();
    let _ = Vec::<u8>::K; let _ = String::with_capacity(3); let _: Result<u8, ()> = Result::Ok(1);
    let _ = Vec::<u8>::clone(&v); let _ = Option::<u8>::is_some(&None); let _ = String::from_utf8(vec![]);
}
fn main() {}
