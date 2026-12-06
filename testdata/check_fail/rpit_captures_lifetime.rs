// E0700: hidden type for `impl Trait` captures a lifetime not in its bounds,
// plus valid look-alikes (bounds mentioning the lifetime, `'a: 'static`, equal
// regions, covariant outlives, RPITIT in traits, `&'static` fields, Copy
// values, disjoint owned-field closure capture, and type parameters).
#![allow(dead_code)]

use std::cell::Cell;
use std::pin::Pin;

trait Tr<'a> {}
impl<T> Tr<'_> for T {}

trait Tr2<'a, 'b> {}
impl<T> Tr2<'_, '_> for T {}

struct Ordinary<'a>(&'a u8);
struct Hold {
    x: [(u32, u32); 4],
    s: &'static str,
    n: u32,
}
struct OwnedWithRef<'a> {
    n: u32,
    r: &'a u8,
}

fn elided(x: &u8) -> impl Sized {
    x
}

fn named<'a>(x: &'a u8) -> impl Sized {
    x
}

fn use_empty<'a>(x: &'a ()) -> impl Sized + use<> {
    x
}

fn closure_ref(x: &u8) -> impl Fn() -> u8 {
    move || *x
}

fn iter_closure(x: &[u8]) -> impl Iterator<Item = u8> {
    [0u8].into_iter().filter_map(|_| Some(x[0]))
}

fn tuple_rpit<'b>(v0: &str, v1: &str, v2: &'b str) -> (impl Iterator<Item = char>, &'b str) {
    (v0.chars().chain(v1.chars()), v2)
}

fn multi_branch<'a, 'b>(c: bool, a: Ordinary<'a>, b: Ordinary<'b>) -> impl Tr2<'a, 'b> {
    if c { a } else { b }
}

fn invariant_escape<'x, 'y>(x: Cell<&'x u32>) -> impl Tr<'y>
where
    'x: 'y,
{
    x
}

async fn async_rpit<'a>(x: &'a u8) -> impl Sized {
    x
}

impl Hold {
    fn iter_field(&self) -> impl Iterator<Item = u32> {
        self.x.iter().map(|a| a.0)
    }

    fn pin_self(self: Pin<&Self>) -> impl Clone {
        self
    }

    // Valid look-alikes
    fn ok_static_field(&self) -> impl Iterator<Item = char> {
        self.s.chars()
    }

    fn ok_copy_field(&self) -> impl Sized {
        self.n
    }

    fn ok_plus_anon(&self) -> impl Iterator<Item = u32> + '_ {
        self.x.iter().map(|a| a.0)
    }
}

// Valid look-alikes
fn ok_named<'a>(x: &'a u8) -> impl Tr<'a> {
    x
}

fn ok_static_bound<'a: 'static>(x: &'a u8) -> impl Sized {
    x
}

fn ok_equal_inv<'a: 'b, 'b: 'a>(x: *mut &'b u8) -> impl Sized + 'a {
    x
}

fn ok_covariant_outlives<'a, 'b: 'a>(a: &'a u8, b: &'b u8) -> impl Tr<'a> {
    (a, b)
}

fn ok_deref_copy(x: &u8) -> impl Sized {
    *x
}

fn ok_closure_copy(x: &u8) -> impl Fn() -> u8 {
    let v = *x;
    move || v
}

fn ok_disjoint_owned<'a>(s: OwnedWithRef<'a>) -> impl Fn() -> u32 {
    move || s.n
}

fn ok_type_param<T>(x: T) -> impl Sized {
    x
}

trait Rpitit {
    fn get(&self) -> impl Sized;
}
impl Rpitit for u8 {
    fn get(&self) -> impl Sized {
        self
    }
}

fn main() {}
