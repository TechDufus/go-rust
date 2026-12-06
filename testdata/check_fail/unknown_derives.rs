// A derive naming no derive macro in scope (std's prelude derives, or a
// name `use` imports): "cannot find derive macro", at the name.
#![allow(dead_code)]
use std::fmt::Debug as Dbg;
#[derive(Eqr)] struct A;
#[derive(Sync, Send)] struct B;
#[derive(Debug, Nope, Clone)] struct C;
// fine
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord, Hash)] struct F;
#[derive(core::fmt::Debug, std::clone::Clone)] struct G;
#[derive(::core::hash::Hash)] struct H;
#[derive(Dbg)] struct I;
fn main() {}
