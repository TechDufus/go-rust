// Pinned tests for extra trait, impl, associated-item, and WF diagnostics:
// E0040, E0790, E0220, E0225, E0046, E0204, E0207, E0223, E0229, E0782, E0747, E0277,
// plus valid look-alikes that must stay accepted.

use std::mem::ManuallyDrop;
use std::ops::{Add, Deref, Range, RangeFull, RangeTo};

// --- E0040: explicit use of destructor method ---
struct DropMe;
impl Drop for DropMe {
    fn drop(&mut self) {}
}
struct OwnDropMethod;
impl OwnDropMethod {
    fn drop(&self) {}
}
impl Drop for OwnDropMethod {
    fn drop(&mut self) {}
}
fn test_e0040() {
    let mut x = DropMe;
    x.drop();
    Drop::drop(&mut x);
    // Valid look-alike: inherent method named `drop` shadows Drop::drop.
    let y = OwnDropMethod;
    y.drop();
}

// --- E0790: unqualified trait associated function / const ---
trait HasItems {
    const K: usize;
    const SELF_K: Self;
    fn static_fn() -> i32;
    fn method(&self) {}
}
struct ImplItems;
impl HasItems for ImplItems {
    const K: usize = 1;
    const SELF_K: Self = ImplItems;
    fn static_fn() -> i32 { 0 }
}
fn test_e0790_const() {
    let _ = HasItems::K;
}
fn test_e0790_fn() {
    let _ = HasItems::static_fn();
}
fn test_e0790_default() {
    let _ = (Default::default(),);
    // Valid look-alikes: Self constrained by expected type or receiver.
    let _: ImplItems = HasItems::SELF_K;
    let _: i32 = Default::default();
    HasItems::method(&ImplItems);
}

// --- E0046: missing required items on std trait impls ---
struct MissingDrop;
impl Drop for MissingDrop {}

struct MissingDeref;
impl Deref for MissingDeref {}

// --- E0204: Copy cannot be implemented ---
#[derive(Copy, Clone)]
struct BadRangeCopy(Range<usize>);

#[derive(Copy, Clone)]
struct OkRangeCopy(RangeFull, RangeTo<usize>);

#[derive(Clone)]
struct Wrapper<T>(T);
impl<S> Copy for Wrapper<S> {}

#[derive(Clone)]
union BadUnionCopy {
    a: ManuallyDrop<String>,
}
impl Copy for BadUnionCopy {}

#[derive(Clone)]
union OkUnionCopy {
    a: u8,
}
impl Copy for OkUnionCopy {}

// --- E0207: unconstrained impl lifetimes & projection-only type params ---
trait OutTrait {
    type Out;
}
struct Holder;
impl<'a> OutTrait for Holder {
    type Out = &'a str;
}
// Valid look-alike: unused impl lifetime is allowed by Rust.
trait EmptyTrait {}
impl<'a> EmptyTrait for Holder {}

struct Wrap<T>(T);
trait HasAssoc {
    type Assoc;
}
impl<T: HasAssoc> Wrap<T::Assoc> {
    fn f() {}
}

// --- E0225: only auto traits as additional trait object bounds ---
trait ObjA {}
trait ObjB {}
type BadDyn1 = dyn ObjA + ObjB;
type BadDyn2 = dyn ObjA + ObjA;
type BadDyn3 = dyn ObjA + Copy;
// Valid look-alike: auto traits may be added and duplicated.
type OkDyn = dyn ObjA + Send + Send + Sync;

// --- E0220: associated type not found ---
trait NoAssoc {}
fn bad_assoc_bound<T: Deref<Trget = i32>>(_: T) {}
trait SelfMissing {
    fn f() -> Self::Missing;
}
fn bad_param_assoc<T>()
where
    T::Baa: std::fmt::Debug,
{
}
// Valid look-alike: supertrait via `where Self: Super` provides assoc type.
trait SuperWithItem {
    type Item;
}
trait SubViaWhere
where
    Self: SuperWithItem,
{
    fn ok() -> Self::Item;
}

// --- E0223: ambiguous associated type ---
trait MyTrait {
    type X;
}
fn bad_ambig_assoc() {
    let _: MyTrait::X;
    let _: <dyn ObjA + 'static>::X;
}

// --- E0229: associated item constraints not allowed here ---
fn bad_assoc_constraint() {
    0.clone::<T = u8>();
}

// --- E0782: expected a type, found a trait (edition 2021) ---
trait HasFn {
    fn exists() -> Self;
}
fn bad_bare_trait_value() {
    HasFn::missing();
}

// --- E0747: generic argument kind mismatch ---
struct ConstBox<const N: usize>;
fn bad_const_arg<K>() -> ConstBox<K> {
    ConstBox
}

// --- E0277: extra Sized, PartialEq, Result::unwrap, TryExpr, async closure ---
trait AssocSized {
    type Item;
}
impl AssocSized for Holder {
    type Item = dyn ObjA;
}

trait NeedsSizedSelf: Add<Output = Self> {}

struct NoDebug;
fn bad_e0277_cases() {
    let a = [0u8; 4];
    let _ = a == &a;
    // Valid look-alike: `[u8; 4] == &[u8]` slice ref is valid.
    let s: &[u8] = &a;
    let _ = a == s;

    let r: Result<(), NoDebug> = Ok(());
    r.unwrap();
}

fn bad_try() -> Result<i32, ()> {
    Err(5)?;
    Ok(1)
}

fn takes_future(_: impl std::future::Future<Output = ()>) {}
fn bad_async_closure_future() {
    takes_future(async || {});
}

fn main() {}
