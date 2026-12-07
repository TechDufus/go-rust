// Pinned const-in-pattern & closure return lifetime tests for noncode_extra.go
// (including valid look-alikes that must stay accepted).
#![allow(dead_code, unused_variables, unreachable_patterns, unused_parens)]

use std::borrow::Cow;

#[derive(Copy, Clone, Eq)]
union ValidUnion {
    a: u8,
}
impl PartialEq for ValidUnion {
    fn eq(&self, _: &Self) -> bool {
        true
    }
}

const UNION_CONST: ValidUnion = ValidUnion { a: 1 };
const DYN_CONST: &'static dyn Send = &7u32;
const NAN_CONST: f64 = f64::NAN;
const FLOAT_OK: f64 = 1.0;
const RAW_REF_CONST: *const u8 = &0;
const RAW_INT_OK: *const u8 = 0 as *const u8;
fn sample_fn() {}
const FN_PTR_CONST: fn() = sample_fn;

#[derive(PartialEq, Eq)]
struct CowWrap(Cow<'static, str>);
const COW_CONST: CowWrap = CowWrap(Cow::Borrowed("hi"));

#[derive(PartialEq)]
struct CyclicThing(&'static CyclicThing);
static CYC_A: CyclicThing = CyclicThing(&CYC_B);
static CYC_B: CyclicThing = CyclicThing(&CYC_A);
const CYC_CONST: &CyclicThing = &CYC_A;

fn main() {
    let u = ValidUnion { a: 1 };
    match u {
        UNION_CONST => {}
        _ => {}
    }
    let d: &dyn Send = &7u32;
    match d {
        DYN_CONST => {}
        _ => {}
    }
    match 1.0f64 {
        NAN_CONST => {}
        FLOAT_OK => {}
        _ => {}
    }
    let p: *const u8 = &0;
    match p {
        RAW_REF_CONST => {}
        RAW_INT_OK => {}
        _ => {}
    }
    let fptr: fn() = sample_fn;
    match fptr {
        FN_PTR_CONST => {}
        _ => {}
    }
    match CowWrap(Cow::Borrowed("x")) {
        COW_CONST => {}
        _ => {}
    }
    if let CYC_CONST = CYC_CONST {}
}
