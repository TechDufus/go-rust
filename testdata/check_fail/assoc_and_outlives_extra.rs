use std::any::{Any, TypeId};
use std::ops::Deref;
use std::vec::IntoIter;

// --- E0271: multiple impls for generic ADT ---
trait Tr {
    type Assoc;
}
struct W<T>(T);
impl Tr for W<i32> {
    type Assoc = u32;
}
impl Tr for W<u32> {
    type Assoc = i32;
}
fn needs_unit<T: Tr<Assoc = ()>>() {}
fn needs_u32<T: Tr<Assoc = u32>>() {}

fn test_multi_impl() {
    needs_unit::<W<i32>>(); // E0271
    needs_u32::<W<i32>>(); // valid look-alike
}

// --- E0271: std Deref<Target = ...> on RPIT ---
trait DerefRet {
    fn bad(&self) -> impl Deref<Target = String> {
        &1i32 // E0271
    }
    fn ok(&self) -> impl Deref<Target = str> {
        String::new() // valid look-alike
    }
}

// --- E0271: std::vec::IntoIter supertrait & cloned() ---
trait SuperIter: Iterator<Item = <Self as SuperIter>::Key> {
    type Key;
}
impl SuperIter for IntoIter<i32> {
    type Key = u32; // E0271
}
impl SuperIter for IntoIter<u8> {
    type Key = u8; // valid look-alike
}

fn test_iter_cloned(it: IntoIter<u8>, slice: &[u8]) {
    let _ = it.cloned(); // E0271
    let _ = slice.iter().cloned(); // valid look-alike
}

// --- E0271: dyn Trait object assoc & supertrait bounds ---
trait Is {
    type T;
}
impl<U> Is for U {
    type T = U;
}
trait Obj {
    type U: Is<T = Self::V>;
    type V;
}
fn is_obj<T: ?Sized + Obj>(_: &T) {}
fn unused_obj(_x: &dyn Obj<U = i32, V = i64>) {} // valid look-alike (unused)
fn test_obj(bad: &dyn Obj<U = i32, V = i64>, ok: &dyn Obj<U = i32, V = i32>) {
    is_obj(bad); // E0271
    is_obj(ok); // valid look-alike
}

trait SuperAB {
    type A;
    type B;
}
trait SameAB: SuperAB<A = <Self as SuperAB>::B> {}
fn take_same<A, B, T: ?Sized + SameAB<B = B>>(_: T::A) {}
fn test_same<A: Copy, B>(a: A) {
    take_same::<A, B, dyn SameAB<A = A, B = B>>(a); // E0271
    take_same::<A, A, dyn SameAB<A = A, B = A>>(a); // valid look-alike
}

// --- E0271: impl where-clause assoc mismatch at <() as Visit>::visit() ---
trait Arr {
    type Elem;
}
trait Visit {
    fn visit() {}
}
impl Arr for () {
    type Elem = ();
}
impl<'a> Visit for () where (): Arr<Elem = &'a ()> {}
trait UnusedVisit {}
impl<'a> UnusedVisit for () where (): Arr<Elem = &'a ()> {} // valid look-alike (unused)

fn test_visit() {
    <() as Visit>::visit(); // E0271
}

// --- E0271: closure F::Output projection where-clause & explicit -> ! ---
trait MyItem {
    type Item;
}
struct S;
impl MyItem for S {
    type Item = u32;
}
fn needs_unit_out<F: Fn() -> S>(_f: F)
where
    F::Output: MyItem<Item = ()>,
{
}
fn needs_u32_out<F: Fn() -> S>(_f: F)
where
    F::Output: MyItem<Item = u32>,
{
}
fn test_closure_assoc<F: FnOnce() -> Result<(), ()>>(f: F) {
    needs_unit_out(|| S); // E0271
    needs_u32_out(|| S); // valid look-alike
    let _ = f().or_else(|_| -> ! { loop {} }); // E0271
}

// --- E0271: GAT Deref<Target = T> bound on impl ---
trait GatDeref<T: Copy> {
    type Item<'a>: Deref<Target = T>;
}
impl<T: Copy + Deref> GatDeref<T> for T {
    type Item<'a> = T; // E0271
}
trait GatDerefOk<T: Copy> {
    type Item<'a>: Deref<Target = T>;
}
impl<T: Copy + Deref<Target = T>> GatDerefOk<T> for T {
    type Item<'a> = T; // valid look-alike
}

// --- E0271: opaque -> impl Trait fn coerced to Box<dyn Fn() -> Concrete> ---
fn make_opaque() -> impl Sized {
    0u8
}
fn make_boxed() -> Box<u8> {
    Box::new(0u8)
}
fn test_fn_opaque() {
    let _: Box<dyn Fn() -> Box<u8>> = Box::new(make_opaque); // E0271
    let _: Box<dyn Fn() -> Box<u8>> = Box::new(make_boxed); // valid look-alike
}

// --- E0310: trait 'static supertrait ---
trait NeedsStatic: Sync + 'static {}
impl<T: Sync> NeedsStatic for T {} // E0310
trait NeedsStaticOk: Sync + 'static {}
impl<T: Sync + 'static> NeedsStaticOk for T {} // valid look-alike

// --- E0310: TypeId::of::<T>() with unrelated &'static return ---
struct VTable(TypeId);
impl VTable {
    fn bad<T>() -> &'static Self {
        let _ = TypeId::of::<T>(); // E0310
        loop {}
    }
    fn ok<T: 'static>() -> &'static Self {
        let _ = TypeId::of::<T>(); // valid look-alike
        loop {}
    }
}

// --- E0310: body WF on Static<T> vs signature implied bound ---
struct Static<T: 'static>(T);
fn body_wf_bad<T>() {
    let _ = None::<Static<T>>; // E0310
}
fn sig_wf_ok<T>(_: Static<T>) {
    let _ = None::<Static<T>>; // valid look-alike
}

// --- E0310: higher-ranked for<'a> T: 'a ---
fn assert_hr_static<T>()
where
    for<'a> T: 'a,
{
}
fn hr_bad<T>() {
    let _ = || {
        assert_hr_static::<T>(); // E0310
    };
}
fn hr_ok<T>()
where
    for<'a> T: 'a,
{
    let _ = || {
        assert_hr_static::<T>(); // valid look-alike
    };
}

// --- E0310: dyn Any::is::<E>() ---
fn any_is_bad<E>(a: &dyn Any) -> bool {
    a.is::<E>() // E0310
}
fn any_is_ok<E: 'static>(a: &dyn Any) -> bool {
    a.is::<E>() // valid look-alike
}

// --- E0310: Box::new(<T as Orig>::f()) RPITIT without 'static ---
trait Orig {
    fn f() -> impl Fn();
}
trait OrigStatic {
    fn f() -> impl Fn() + 'static;
}
fn rpitit_bad<T: Orig>() -> Box<dyn Fn()> {
    Box::new(<T as Orig>::f()) // E0310
}
fn rpitit_ok<T: OrigStatic>() -> Box<dyn Fn()> {
    Box::new(<T as OrigStatic>::f()) // valid look-alike
}

// --- E0310: async fn in trait returning &'static impl Marker ---
trait Marker {}
trait AsyncRefTrait {
    async fn bad() -> &'static impl Marker; // E0310
    async fn ok() -> &'static (impl Marker + 'static); // valid look-alike
}

// --- E0310: trait-impl 'static bound in struct WF ---
trait TupleTrait {}
impl<X: 'static> TupleTrait for (X,) {}
struct Wrap<T: TupleTrait>(T);
trait Mark {}
impl<X> Mark for Wrap<(X,)> {} // E0310
trait MarkOk {}
impl<X: 'static> MarkOk for Wrap<(X,)> {} // valid look-alike

// --- E0310: &'static T::Gat<'_> in local annotation ---
trait HasGat {
    type Gat<'a>;
}
trait HasStaticGat {
    type Gat<'a>: 'static;
}
fn gat_local_bad<T: HasGat>() {
    let _: &'static T::Gat<'_>; // E0310
}
fn gat_local_ok<T: HasStaticGat>() {
    let _: &'static T::Gat<'_>; // valid look-alike
}

// --- E0310: associated type T::Item boxed into Box<dyn Boxed + 'static> ---
trait Boxed {}
trait IterObj {
    type Item: Boxed;
    fn into_item(self) -> Self::Item;
}
fn box_assoc_bad<T: IterObj>(v: T) -> Box<dyn Boxed + 'static> {
    let item = v.into_item();
    Box::new(item) // E0310
}
fn box_assoc_ok<T: IterObj>(v: T) -> Box<dyn Boxed + 'static>
where
    T::Item: 'static,
{
    let item = v.into_item();
    Box::new(item) // valid look-alike
}

fn main() {}
