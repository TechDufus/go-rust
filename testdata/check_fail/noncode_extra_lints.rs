// Pinned lint tests for noncode_extra.go covering allow-by-default lints,
// warn-by-default lints, and valid look-alikes that must stay accepted.
#![allow(dead_code, unused_variables, unreachable_patterns, unused_parens)]
#![deny(
    refining_impl_trait,
    impl_trait_overcaptures,
    drop_bounds,
    variant_size_differences,
    closure_returning_async_block,
    explicit_outlives_requirements,
    coherence_leak_check,
    for_loops_over_fallibles,
    named_arguments_used_positionally,
    async_fn_in_trait,
    non_upper_case_globals
)]

fn overcap_bad<'a>(x: &'a i32) -> impl Sized {
    *x
}
fn overcap_ok<'a>(x: &'a i32) -> impl Sized + 'a {
    *x
}
fn overcap_ok_use<'a>(x: &'a i32) -> impl Sized + use<> {
    *x
}

pub trait RefineTr {
    fn rpit() -> impl Sized;
    fn rpit_same() -> impl Sized;
}
pub struct RefineImpl;
impl RefineTr for RefineImpl {
    fn rpit() -> () {}
    fn rpit_same() -> impl Sized {}
}

pub trait AsyncPubTr {
    async fn pub_async();
}
trait AsyncPrivTr {
    async fn priv_async();
}

fn drop_bound_bad<T: Drop>() {}
fn lowercase_const_param<const x: u32>() {}
fn upper_const_param<const X: u32>() {}

enum BigEnum {
    Small(u8),
    Huge([u8; 1024]),
}
enum BalancedEnum {
    A(u32),
    B(u64),
}

struct ExplicitOutlivesBad<'a, T: 'a> {
    r: &'a T,
}
struct ExplicitOutlivesUnsizedOk<'a, T: 'a + ?Sized> {
    r: &'a T,
}

trait LeakTr {}
impl<'a> LeakTr for fn(&'a u8) {}
impl LeakTr for fn(&u8) {}

fn main() {
    let _ = || async {};
    let _ = async || {};

    for _ in None::<i32> {}
    let _ = format!("{:?}", world = "world");
    let _ = format!("{world:?}", world = "world");
}
